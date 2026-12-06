----------------------------- MODULE ReducerBatch -----------------------------
(***************************************************************************)
(* Reducer multi-row batch claim, rank-once window rewrite equivalence,    *)
(* cross-domain and cross-source fairness ordering, and whole-batch        *)
(* 23505 rollback (#12040, contract rows batch:rank-once-equivalence and   *)
(* batch:fairness-order). Models claimReducerWorkBatchQuery and            *)
(* reducerClaimBatchFunnelQuery (reducer_queue_batch_query.go,             *)
(* reducer_queue_batch_claim_gates.go, reducer_queue_batch_locked_arms.go, *)
(* reducer_queue_batch.go, reducer_queue_claim_scan.go):                   *)
(*                                                                         *)
(*  ClaimSnapshot(w)  evaluates the rank-once CTE chain                    *)
(*      (base -> reps_ranked -> reps -> source_heads -> candidate ->       *)
(*      locked_search_doc_reserved + locked_rest):                         *)
(*      - base: claimable rows not in stale_reducer_candidates matching $2 *)
(*      - reps_ranked (WHERE readiness_ok): w_same (claimed_running_first, *)
(*        is_search_doc, updated_at, id) and w_fairsame (is_search_doc,    *)
(*        updated_at, id)                                                  *)
(*      - reps: peer_flag = (fair_same_rn=1 /\ projector_ok),              *)
(*        reducer_domain_fair_rank = running sum of peer_flag - peer_flag  *)
(*      - live_fence_keys: global (no $2, no readiness, no claim_until)    *)
(*      - source_heads (#11891): over admitted reps (same_rn=1 /\          *)
(*        projector_ok /\ ~live_fenced)                                    *)
(*      - locked_search_doc_reserved (#10568): up to 1 search_doc row      *)
(*      - locked_rest: up to BatchLimit - |reserved| rows in fairness order*)
(*  ClaimCommit(w)  applies EvalPlanQual row-self rechecks (status,        *)
(*      claim_until, ~stale) and atomic batch UPDATE: if any surviving row *)
(*      hits fact_work_items_reducer_live_lease_uniq (23505), the ENTIRE   *)
(*      batch rolls back atomically (no partial claims).                   *)
(*  AckBatch(w) / Stall(r) / AbandonedExpire(r)                            *)
(*      plus MakeReady, UnreadyExpiredHolder, MakeProjDone, SupersedeRow.  *)
(*                                                                         *)
(* Properties:                                                             *)
(*  NoDoubleClaim: at most one claimed row per conflict key and at most    *)
(*      one accepted holder per row.                                       *)
(*  RankOnceEquivalence: in every state and for every domain filter and    *)
(*      projector-drain flag, the rank-once window chain produces the      *)
(*      EXACT same candidate set, domain fair rank (including #4137        *)
(*      non-member edges), and source fair rank as the pre-rewrite         *)
(*      correlated-subquery specification.                                 *)
(*  BatchFairnessOrder: every snapshot selection respects exact priority   *)
(*      order, reserves a slot for search_doc (#10568), never lets an      *)
(*      older domain starve a newer domain (#3385), never lets a noisy     *)
(*      source starve a quiet source in one domain (#11891), and excludes  *)
(*      non-claimable/stale/unready/blocked rows from fair rank (#3385 P1).*)
(*  BatchAtomicity: a 23505 lease-index conflict rolls back the entire     *)
(*      batch atomically (no partial commit).                              *)
(*  NoBatchStarvation: every non-stale row eventually completes.           *)
(*                                                                         *)
(* Abstracted away: semantic_entity_materialization global cap and         *)
(* gate_waited_generations boost, advisory lock contention (#12143),       *)
(* heartbeat/token fencing (ReducerLease), and wait parks                  *)
(* (ReducerFailBatch).                                                     *)
(***************************************************************************)
EXTENDS Naturals, FiniteSets

CONSTANTS Workers, BatchLimit, MaxStalls, MaxSupersedes

None == "none"
Rows == {"r1", "r2", "r3", "r4", "r5", "r6"}
Statuses == {"pending", "claimed", "succeeded"}
DomainFilters == {"all", "d1_only", "d2_only"}
SnapFilters == {"all", "d2_only"}
Domains == {"d1", "d2", "search_doc"}
Sources == {"s1", "s2", "s3", "s4"}
CKeys == {"k1", "k2", "k3", "k4", "k5"}

\* Static row catalog exercising:
\*  - r1, r2: (d1, s1, k1) same-key siblings; r2 older but starts unready ->
\*    exercises same_rn vs fair_same_rn (#4137 non-member) & live_fence_keys
\*  - r3: (d1, s1, k2) 2nd key in (d1, s1), projector-drain gated initially
\*  - r4: (d1, s2, k3) quiet source s2 within d1
\*  - r5: (d2, s3, k4) newer domain d2 competing against d1
\*  - r6: (search_doc, s4, k5) reserved slot (#10568)
DomainOf(r) ==
    CASE r \in {"r1", "r2", "r3", "r4"} -> "d1"
      [] r = "r5"                       -> "d2"
      [] r = "r6"                       -> "search_doc"

SourceOf(r) ==
    CASE r \in {"r1", "r2", "r3"} -> "s1"
      [] r = "r4"                 -> "s2"
      [] r = "r5"                 -> "s3"
      [] r = "r6"                 -> "s4"

CKeyOf(r) ==
    CASE r \in {"r1", "r2"} -> "k1"
      [] r = "r3"           -> "k2"
      [] r = "r4"           -> "k3"
      [] r = "r5"           -> "k4"
      [] r = "r6"           -> "k5"

IdOrder(r) ==
    CASE r = "r1" -> 1 [] r = "r2" -> 2 [] r = "r3" -> 3
      [] r = "r4" -> 4 [] r = "r5" -> 5 [] r = "r6" -> 6

ProjHasLive(r) == (r = "r3")
IsSearchDoc(r) == IF DomainOf(r) = "search_doc" THEN 1 ELSE 0

VARIABLES
    status,         \* fact_work_items.status per row
    ready,          \* readiness_ok per row
    stale,          \* stale_reducer_candidates membership per row
    appExp,         \* claim_until <= $1 per row
    updatedAt,      \* updated_at timestamp per row
    holder,         \* worker currently owning the newest claim on row, or None
    projDrain,      \* $5 RequireProjectorDrainBeforeClaim gate active
    phase,          \* worker phase: "idle", "snap", "held"
    snapBatch,      \* set of rows worker snapshotted in ClaimSnapshot
    heldRows,       \* set of rows worker holds after ClaimCommit
    stallBudget,    \* environment bound on lease stalls
    unreadyBudget,  \* environment bound on unready flips (#11916 edge)
    supBudget       \* environment bound on stale-generation supersedes

vars == <<status, ready, stale, appExp, updatedAt, holder, projDrain,
          phase, snapBatch, heldRows, stallBudget, unreadyBudget, supBudget>>

Init ==
    /\ status = [r \in Rows |-> "pending"]
    /\ ready = [r \in Rows |-> (r # "r2")]
    /\ stale = [r \in Rows |-> FALSE]
    /\ appExp = [r \in Rows |-> FALSE]
    /\ updatedAt = [r \in Rows |->
            CASE r = "r1" -> 2 [] r = "r2" -> 1 [] r = "r3" -> 3
              [] r = "r4" -> 4 [] r = "r5" -> 5 [] r = "r6" -> 6]
    /\ holder = [r \in Rows |-> None]
    /\ projDrain = TRUE
    /\ phase = [w \in Workers |-> "idle"]
    /\ snapBatch = [w \in Workers |-> {}]
    /\ heldRows = [w \in Workers |-> {}]
    /\ stallBudget = MaxStalls
    /\ unreadyBudget = 1
    /\ supBudget = MaxSupersedes

\* --- Shared predicates -----------------------------------------------------

DomAllow(r, df) ==
    \/ df = "all"
    \/ (df = "d1_only" /\ DomainOf(r) = "d1")
    \/ (df = "d2_only" /\ DomainOf(r) = "d2")

RowSelfClaimable(r) ==
    status[r] = "pending" \/ (status[r] = "claimed" /\ appExp[r])

AgeBefore(a, b) ==
    \/ updatedAt[a] < updatedAt[b]
    \/ (updatedAt[a] = updatedAt[b] /\ IdOrder(a) < IdOrder(b))

SameOrderBefore(a, b) ==
    LET ca == IF status[a] = "claimed" THEN 0 ELSE 1
        cb == IF status[b] = "claimed" THEN 0 ELSE 1
    IN \/ ca < cb
       \/ (ca = cb /\ IsSearchDoc(a) < IsSearchDoc(b))
       \/ (ca = cb /\ IsSearchDoc(a) = IsSearchDoc(b) /\ AgeBefore(a, b))

FairSameOrderBefore(a, b) ==
    \/ IsSearchDoc(a) < IsSearchDoc(b)
    \/ (IsSearchDoc(a) = IsSearchDoc(b) /\ AgeBefore(a, b))

ProjGateOK(r, pd) == ~pd \/ ~ProjHasLive(r)

\* live_fence_keys (#10630, #11916, #10935): ALL claimed/running reducer
\* rows regardless of claim_until, readiness, or $2 domain filter.
LiveFenced(r) ==
    \E f \in Rows : status[f] = "claimed" /\ CKeyOf(f) = CKeyOf(r) /\ f # r

CorrelatedLiveFenced(r) ==
    \E f \in Rows : status[f] = "claimed" /\ CKeyOf(f) = CKeyOf(r) /\ f # r

\* --- Rank-once window CTE chain (claimReducerWorkBatchQuery) ---------------

RepsRankedSet(df) ==
    {r \in Rows : RowSelfClaimable(r) /\ ~stale[r] /\ DomAllow(r, df) /\ ready[r]}

\* Overridable rank-once w_same winner (claimed_running_first, is_search_doc, updated_at, id).
RankOnceSameRN1(r, repsSet) ==
    ~\E q \in repsSet : CKeyOf(q) = CKeyOf(r) /\ SameOrderBefore(q, r)

SameRN1In(r, repsSet) == RankOnceSameRN1(r, repsSet)

FairSameRN1In(r, repsSet) ==
    ~\E q \in repsSet : CKeyOf(q) = CKeyOf(r) /\ FairSameOrderBefore(q, r)

\* Independent pre-rewrite correlated reference predicates.
CorrelatedSameRN1(r, repsSet) ==
    ~\E q \in repsSet : CKeyOf(q) = CKeyOf(r) /\ SameOrderBefore(q, r)

CorrelatedFairSameRN1(r, repsSet) ==
    ~\E q \in repsSet : CKeyOf(q) = CKeyOf(r) /\ FairSameOrderBefore(q, r)

\* Overridable operator for rank-once domain fair rank (SUM(peer_flag) - peer_flag).
RankOnceDomFairRankFor(r, repsSet, peerSet) ==
    Cardinality({q \in peerSet : DomainOf(q) = DomainOf(r) /\ (AgeBefore(q, r) \/ q = r)})
    - (IF r \in peerSet THEN 1 ELSE 0)

\* Overridable operator for source_heads (#11891: over admitted rows only).
SourceHeadsIn(admittedSet, repsSet, pd) ==
    {r \in admittedSet :
        ~\E q \in admittedSet :
            DomainOf(q) = DomainOf(r) /\ SourceOf(q) = SourceOf(r) /\ FairSameOrderBefore(q, r)}

\* --- Fairness ordering and batch selection (locked arms) -------------------

SourceInflightMap ==
    [s \in Sources |->
        Cardinality({q \in Rows : status[q] = "claimed" /\ ~appExp[q] /\ SourceOf(q) = s})]

DomainInflightMap ==
    [d \in Domains |->
        Cardinality({q \in Rows : status[q] = "claimed" /\ ~appExp[q] /\ DomainOf(q) = d})]

ReclaimRank(r) == IF status[r] = "claimed" THEN 0 ELSE 1

RestScore(r, domRank, srcRank, srcInf, domInf) ==
    LET ra == ReclaimRank(r)
        da == IsSearchDoc(r)
        si == srcInf[SourceOf(r)]
        sf == srcRank[r]
        df == domRank[r]
        di == domInf[DomainOf(r)]
    IN ((((((ra * 2 + da) * 8 + si) * 2 + sf) * 8 + df) * 8 + di) * 16 + updatedAt[r]) * 8 + IdOrder(r)

RestKeyBefore(a, b, domRank, srcRank, srcInf, domInf) ==
    RestScore(a, domRank, srcRank, srcInf, domInf) < RestScore(b, domRank, srcRank, srcInf, domInf)

ReservedArm(cand) ==
    LET sd == {r \in cand : IsSearchDoc(r) = 1} IN
    {r \in sd : ~\E q \in sd :
        \/ ReclaimRank(q) < ReclaimRank(r)
        \/ (ReclaimRank(q) = ReclaimRank(r) /\ AgeBefore(q, r))}

SelectBatch(df, pd) ==
    LET repsSet == RepsRankedSet(df)
        cand == {r \in repsSet : SameRN1In(r, repsSet) /\ ProjGateOK(r, pd) /\ ~LiveFenced(r)}
        peerSet == {r \in repsSet : FairSameRN1In(r, repsSet) /\ ProjGateOK(r, pd)}
        srcHeads == SourceHeadsIn(cand, repsSet, pd)
        domRank == [r \in cand |-> RankOnceDomFairRankFor(r, repsSet, peerSet)]
        srcRank == [r \in cand |-> IF r \in srcHeads THEN 0 ELSE 1]
        srcInf == SourceInflightMap
        domInf == DomainInflightMap
        res == ReservedArm(cand)
        pool == cand \ res
        cap == BatchLimit - Cardinality(res)
        rest == {r \in pool : Cardinality({q \in pool : RestKeyBefore(q, r, domRank, srcRank, srcInf, domInf)}) < cap}
    IN res \cup rest

\* --- Holder fence & unique index -------------------------------------------

FenceAccepts(w, r) ==
    r \in heldRows[w] /\ status[r] = "claimed" /\ holder[r] = w

UniqueLeaseIndexAllowsBatch(S) ==
    /\ \A r \in S : ~\E o \in Rows \ {r} : CKeyOf(o) = CKeyOf(r) /\ status[o] = "claimed"
    /\ \A a, b \in S : a # b => CKeyOf(a) # CKeyOf(b)

ApplyBatchCommit(w, epqOK) ==
    IF UniqueLeaseIndexAllowsBatch(epqOK)
    THEN /\ status' = [r \in Rows |-> IF r \in epqOK THEN "claimed" ELSE status[r]]
         /\ appExp' = [r \in Rows |-> IF r \in epqOK THEN FALSE ELSE appExp[r]]
         /\ updatedAt' = [r \in Rows |-> IF r \in epqOK THEN 7 ELSE updatedAt[r]]
         /\ holder' = [r \in Rows |-> IF r \in epqOK THEN w ELSE holder[r]]
         /\ phase' = [phase EXCEPT ![w] = "held"]
         /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
         /\ heldRows' = [heldRows EXCEPT ![w] = epqOK]
    \* 23505 on fact_work_items_reducer_live_lease_uniq: WHOLE batch rolls back.
    ELSE /\ phase' = [phase EXCEPT ![w] = "idle"]
         /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
         /\ UNCHANGED <<status, updatedAt, appExp, holder, heldRows>>

\* --- Actions ---------------------------------------------------------------

ClaimSnapshot(w) ==
    /\ phase[w] = "idle"
    /\ \E df \in SnapFilters :
        LET batch == SelectBatch(df, projDrain) IN
        /\ batch # {}
        /\ phase' = [phase EXCEPT ![w] = "snap"]
        /\ snapBatch' = [snapBatch EXCEPT ![w] = batch]
    /\ UNCHANGED <<status, ready, stale, appExp, updatedAt, holder,
                   projDrain, heldRows, stallBudget, unreadyBudget, supBudget>>

ClaimCommit(w) ==
    /\ phase[w] = "snap"
    /\ LET epqOK == {r \in snapBatch[w] : RowSelfClaimable(r) /\ ~stale[r]} IN
        IF epqOK = {}
        THEN /\ phase' = [phase EXCEPT ![w] = "idle"]
             /\ snapBatch' = [snapBatch EXCEPT ![w] = {}]
             /\ UNCHANGED <<status, updatedAt, appExp, holder, heldRows>>
        ELSE ApplyBatchCommit(w, epqOK)
    /\ UNCHANGED <<ready, stale, projDrain, stallBudget, unreadyBudget, supBudget>>

AckBatch(w) ==
    /\ phase[w] = "held"
    /\ LET ok == {r \in heldRows[w] : FenceAccepts(w, r)} IN
        /\ status' = [r \in Rows |-> IF r \in ok THEN "succeeded" ELSE status[r]]
        /\ holder' = [r \in Rows |-> IF r \in ok THEN None ELSE holder[r]]
        /\ phase' = [phase EXCEPT ![w] = "idle"]
        /\ heldRows' = [heldRows EXCEPT ![w] = {}]
    /\ UNCHANGED <<ready, stale, appExp, updatedAt, projDrain, snapBatch,
                   stallBudget, unreadyBudget, supBudget>>

Stall(r) ==
    /\ status[r] = "claimed" /\ ~appExp[r] /\ stallBudget > 0
    /\ appExp' = [appExp EXCEPT ![r] = TRUE]
    /\ stallBudget' = stallBudget - 1
    /\ UNCHANGED <<status, ready, stale, updatedAt, holder, projDrain,
                   phase, snapBatch, heldRows, unreadyBudget, supBudget>>

HolderAlive(r) ==
    \E w \in Workers : phase[w] = "held" /\ FenceAccepts(w, r)

AbandonedExpire(r) ==
    /\ status[r] = "claimed" /\ ~appExp[r] /\ ~HolderAlive(r)
    /\ appExp' = [appExp EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<status, ready, stale, updatedAt, holder, projDrain,
                   phase, snapBatch, heldRows, stallBudget,
                   unreadyBudget, supBudget>>

MakeReady(r) ==
    /\ ~ready[r]
    /\ ready' = [ready EXCEPT ![r] = TRUE]
    /\ UNCHANGED <<status, stale, appExp, updatedAt, holder, projDrain,
                   phase, snapBatch, heldRows, stallBudget,
                   unreadyBudget, supBudget>>

UnreadyExpiredHolder ==
    /\ unreadyBudget > 0
    /\ status["r1"] = "claimed" /\ appExp["r1"] /\ ready["r1"]
    /\ ready' = [ready EXCEPT !["r1"] = FALSE]
    /\ unreadyBudget' = unreadyBudget - 1
    /\ UNCHANGED <<status, stale, appExp, updatedAt, holder, projDrain,
                   phase, snapBatch, heldRows, stallBudget, supBudget>>

MakeProjDone ==
    /\ projDrain
    /\ projDrain' = FALSE
    /\ UNCHANGED <<status, ready, stale, appExp, updatedAt, holder,
                   phase, snapBatch, heldRows, stallBudget,
                   unreadyBudget, supBudget>>

SupersedeRow(r) ==
    /\ supBudget > 0 /\ status[r] = "pending" /\ ~stale[r]
    /\ r = "r4"
    /\ stale' = [stale EXCEPT ![r] = TRUE]
    /\ supBudget' = supBudget - 1
    /\ UNCHANGED <<status, ready, stale, appExp, updatedAt, holder, projDrain,
                   phase, snapBatch, heldRows, stallBudget, unreadyBudget>>

Next ==
    \/ \E w \in Workers : ClaimSnapshot(w) \/ ClaimCommit(w) \/ AckBatch(w)
    \/ \E r \in Rows : Stall(r) \/ AbandonedExpire(r) \/ MakeReady(r) \/ SupersedeRow(r)
    \/ UnreadyExpiredHolder \/ MakeProjDone

Fairness ==
    /\ \A w \in Workers : WF_vars(ClaimCommit(w)) /\ WF_vars(AckBatch(w))
    /\ \A r \in Rows : WF_vars(AbandonedExpire(r)) /\ WF_vars(MakeReady(r))
    /\ WF_vars(MakeProjDone)

Spec == Init /\ [][Next]_vars /\ Fairness

-----------------------------------------------------------------------------
TypeOK ==
    /\ status \in [Rows -> Statuses]
    /\ ready \in [Rows -> BOOLEAN]
    /\ stale \in [Rows -> BOOLEAN]
    /\ appExp \in [Rows -> BOOLEAN]
    /\ holder \in [Rows -> Workers \cup {None}]
    /\ projDrain \in BOOLEAN
    /\ phase \in [Workers -> {"idle", "snap", "held"}]

NoDoubleClaim ==
    /\ \A r \in Rows :
          Cardinality({w \in Workers : phase[w] = "held" /\ FenceAccepts(w, r)}) <= 1
    /\ \A k \in CKeys :
          Cardinality({r \in Rows : CKeyOf(r) = k /\ status[r] = "claimed"}) <= 1

\* batch:rank-once-equivalence (#3624 Track 2, #11891, #11916)
RankOnceEquivalence ==
    \A df \in DomainFilters, pd \in BOOLEAN :
        LET repsSet == RepsRankedSet(df)
            roCand == {r \in repsSet : SameRN1In(r, repsSet) /\ ProjGateOK(r, pd) /\ ~LiveFenced(r)}
            peerSet == {r \in repsSet : FairSameRN1In(r, repsSet) /\ ProjGateOK(r, pd)}
            srcHeads == SourceHeadsIn(roCand, repsSet, pd)
            corrCand == {r \in repsSet : ProjGateOK(r, pd) /\ CorrelatedSameRN1(r, repsSet) /\ ~CorrelatedLiveFenced(r)}
        IN
        /\ roCand = corrCand
        /\ \A r \in roCand :
            /\ RankOnceDomFairRankFor(r, repsSet, peerSet) =
                   Cardinality({q \in repsSet :
                       /\ ProjGateOK(q, pd)
                       /\ DomainOf(q) = DomainOf(r)
                       /\ CorrelatedFairSameRN1(q, repsSet)
                       /\ AgeBefore(q, r)})
            /\ (IF r \in srcHeads THEN 0 ELSE 1) =
                   (IF \E q \in corrCand :
                           DomainOf(q) = DomainOf(r) /\ SourceOf(q) = SourceOf(r) /\ FairSameOrderBefore(q, r)
                    THEN 1 ELSE 0)

\* batch:fairness-order (#3385, #8024, #10568, #11891)
BatchFairnessOrder ==
    LET srcInf == SourceInflightMap
        domInf == DomainInflightMap
    IN
    \A df \in DomainFilters, pd \in BOOLEAN :
        LET repsSet == RepsRankedSet(df)
            cand == {r \in repsSet : SameRN1In(r, repsSet) /\ ProjGateOK(r, pd) /\ ~LiveFenced(r)}
            peerSet == {r \in repsSet : FairSameRN1In(r, repsSet) /\ ProjGateOK(r, pd)}
            srcHeads == SourceHeadsIn(cand, repsSet, pd)
            domRank == [r \in cand |-> RankOnceDomFairRankFor(r, repsSet, peerSet)]
            srcRank == [r \in cand |-> IF r \in srcHeads THEN 0 ELSE 1]
            res == ReservedArm(cand)
            pool == cand \ res
            cap == BatchLimit - Cardinality(res)
            restSel == {r \in pool : Cardinality({q \in pool : RestKeyBefore(q, r, domRank, srcRank, srcInf, domInf)}) < cap}
            sel == res \cup restSel
        IN
        /\ (\E r \in cand : IsSearchDoc(r) = 1) => (\E r \in sel : IsSearchDoc(r) = 1)
        /\ \A s \in restSel, u \in (pool \ restSel) :
               ~RestKeyBefore(u, s, domRank, srcRank, srcInf, domInf)
        /\ \A d1, d2 \in {"d1", "d2"} :
            (d1 # d2
             /\ (\E r \in pool : DomainOf(r) = d2 /\ ReclaimRank(r) = 1 /\ srcInf[SourceOf(r)] = 0 /\ domInf[d2] = 0)
             /\ (Cardinality({s \in restSel : DomainOf(s) = d1 /\ ReclaimRank(s) = 1 /\ srcInf[SourceOf(s)] = 0 /\ domInf[d1] = 0}) >= 2))
            => (\E s \in restSel : DomainOf(s) = d2)
        /\ \A d \in {"d1", "d2"} : \A s1, s2 \in {"s1", "s2", "s3"} :
            (s1 # s2
             /\ (\E r \in pool : DomainOf(r) = d /\ SourceOf(r) = s2 /\ ReclaimRank(r) = 1 /\ srcInf[s2] = 0)
             /\ (Cardinality({s \in restSel : DomainOf(s) = d /\ SourceOf(s) = s1 /\ ReclaimRank(s) = 1 /\ srcInf[s1] = 0 /\ domInf[d] = 0}) >= 2))
            => (\E s \in restSel : DomainOf(s) = d /\ SourceOf(s) = s2)
        /\ \A d \in {"d1", "d2"} : \A s1, s2 \in {"s1", "s2", "s3"} :
            (s1 # s2
             /\ (\E r \in pool : DomainOf(r) = d /\ SourceOf(r) = s2 /\ ReclaimRank(r) = 1 /\ srcInf[s2] = 0)
             /\ (\E s \in restSel : DomainOf(s) = d /\ SourceOf(s) = s1 /\ ReclaimRank(s) = 1 /\ srcInf[s1] > 0))
            => (\E s \in restSel : DomainOf(s) = d /\ SourceOf(s) = s2)

BatchAtomicity ==
    [][\A w \in Workers :
        (phase[w] = "snap" /\ phase'[w] # "snap") =>
            LET epqOK == {r \in snapBatch[w] : RowSelfClaimable(r) /\ ~stale[r]} IN
            IF epqOK # {} /\ UniqueLeaseIndexAllowsBatch(epqOK)
            THEN /\ phase'[w] = "held"
                 /\ heldRows'[w] = epqOK
                 /\ \A r \in epqOK : status'[r] = "claimed" /\ holder'[r] = w
                 /\ \A r \in Rows \ epqOK : status'[r] = status[r] /\ holder'[r] = holder[r]
            ELSE /\ phase'[w] = "idle"
                 /\ heldRows'[w] = heldRows[w]
                 /\ status' = status
                 /\ holder' = holder]_vars

SnapshotFairness ==
    \A w \in Workers :
        ([]<> ~(phase[w] = "idle"
                 /\ \E r \in Rows : RowSelfClaimable(r) /\ ~stale[r] /\ ready[r]
                                    /\ ProjGateOK(r, projDrain) /\ ~LiveFenced(r)))
        \/ ([]<> (phase[w] # "idle"))

NoBatchStarvation ==
    SnapshotFairness =>
        (\A r \in Rows : ~stale[r] ~> (status[r] = "succeeded" \/ stale[r]))
=============================================================================
