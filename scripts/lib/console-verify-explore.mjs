// Seeded property/exploratory traversal over the Console feature map. Pure with
// respect to the browser: it drives whatever session it is handed.
//
// Phase 1 opens every feature and runs its mapped interactions in order; a
// missing target there means the map has drifted and fails the run. Phase 2 is
// a random walk (open, interaction, back, forward) where an interaction whose
// target is not on the current page, or is covered by an overlay, is skipped.
// The runtime invariants are checked after every transition.

const TRACE_LINES = 25;
const WALK_MOVES = ["open", "open", "interact", "interact", "interact", "interact", "interact"];
const HISTORY_MOVES = ["back", "forward"];

/** mulberry32: a small deterministic PRNG so a seed replays a traversal. */
export function createRandom(seed) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let value = state;
    value = Math.imul(value ^ (value >>> 15), value | 1);
    value ^= value + Math.imul(value ^ (value >>> 7), value | 61);
    return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
  };
}

function pick(random, items) {
  return items[Math.floor(random() * items.length)];
}

function shuffled(random, items) {
  const copy = items.slice();
  for (let at = copy.length - 1; at > 0; at -= 1) {
    const other = Math.floor(random() * (at + 1));
    [copy[at], copy[other]] = [copy[other], copy[at]];
  }
  return copy;
}

const describeStep = (step) => `${step.action} ${step.target}`;

/**
 * Traverse features. only is the --feature filter the caller applied to them,
 * repeated in the replay line so that it reproduces the same traversal.
 */
export async function explore(driver, features, { seed, steps, only = [], log = () => {} }) {
  const random = createRandom(seed);
  const trace = [];
  const summary = { seed, opened: 0, interactions: 0, history: 0, skipped: 0 };
  let current;
  // Distinct ids, so that opened is coverage: the walk's reopens do not add to it.
  const opened = new Set();

  const transition = async (label, act) => {
    trace.push(label);
    log(label);
    await act();
    await driver.checkInvariants();
  };
  const open = async (feature) => {
    current = feature;
    await transition(`open ${feature.id}`, () => driver.open(feature.id));
    opened.add(feature.id);
    summary.opened = opened.size;
  };
  const interact = async (step) => {
    await transition(describeStep(step), () => driver.interact(step));
    summary.interactions += 1;
  };
  // A click or a history move can leave the page on another route, so the walk
  // asks the driver what is displayed. A page on none of these features reopens.
  const resync = async () => {
    const id = await driver.showing();
    const shown = features.find((feature) => feature.id === id);
    if (shown === undefined) await open(current);
    else current = shown;
  };

  try {
    for (const feature of shuffled(random, features)) {
      await open(feature);
      for (const step of feature.interactions) {
        if (!(await driver.isActionable(step))) {
          throw new Error(`${feature.id}: ${describeStep(step)} is not actionable`);
        }
        await interact(step);
      }
    }
    for (let index = 0; index < steps; index += 1) {
      // One move in eight walks browser history.
      const move = random() < 0.125 ? pick(random, HISTORY_MOVES) : pick(random, WALK_MOVES);
      if (move === "open") {
        await open(pick(random, features));
      } else if (move === "interact") {
        await resync();
        const step = pick(random, current.interactions);
        if (await driver.isActionable(step)) await interact(step);
        else summary.skipped += 1;
      } else {
        await transition(move, () => driver.history(move));
        summary.history += 1;
      }
    }
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    const recent = trace.slice(-TRACE_LINES).join("\n  ");
    const filter = only.map((id) => ` --feature ${id}`).join("");
    throw new Error(
      `${message}\nreplay with: explore --seed ${seed} --steps ${steps}${filter}\n` +
        `last transitions:\n  ${recent}`,
    );
  }
  return summary;
}
