// pages/deadCode/DeadCodeInvestigationPolicyPanel.tsx
// Root policy, language maturity, and observed exactness blockers disclosure (#12806).

import { maturityTone } from "./deadCodeTabState";
import type { DeadCodeInvestigationPage } from "../../api/deadCodeWorkbench";
import { Badge } from "../../components/atoms";

export function DeadCodeInvestigationPolicyPanel({
  page,
}: {
  readonly page: DeadCodeInvestigationPage;
}): React.JSX.Element {
  return (
    <details className="dead-code-disclosure">
      <summary>Root policy, language maturity &amp; exactness blockers</summary>
      <div className="dead-code-policy-grid">
        <div>
          <h4 style={{ fontSize: 13, marginBottom: 6 }}>Language maturity</h4>
          <div className="dead-code-badge-row">
            {Object.entries(page.languageMaturity).map(([lang, maturity]) => (
              <Badge key={lang} tone={maturityTone(maturity)}>
                {lang}: {maturity}
              </Badge>
            ))}
          </div>
        </div>
        <div>
          <h4 style={{ fontSize: 13, marginBottom: 6 }}>Root policy</h4>
          <div className="dead-code-badge-row">
            <Badge tone={page.rootPolicy.testsExcluded ? "teal" : "warn"}>
              tests excluded: {page.rootPolicy.testsExcluded ? "yes" : "no"}
            </Badge>
            <Badge tone={page.rootPolicy.generatedCodeExcluded ? "teal" : "warn"}>
              generated excluded: {page.rootPolicy.generatedCodeExcluded ? "yes" : "no"}
            </Badge>
            <Badge tone="neutral">
              parser framework roots: {page.rootPolicy.frameworkRootsFromParserMetadata}
            </Badge>
          </div>
        </div>
        {Object.keys(page.observedExactnessBlockers).length > 0 ? (
          <div>
            <h4 style={{ fontSize: 13, marginBottom: 6 }}>Observed exactness blockers</h4>
            <div className="dead-code-badge-row">
              {Object.entries(page.observedExactnessBlockers).flatMap(([lang, blockers]) =>
                blockers.map((blocker) => (
                  <Badge key={`${lang}:${blocker}`} tone="warn">
                    {lang}: {blocker}
                  </Badge>
                )),
              )}
            </div>
          </div>
        ) : null}
      </div>
    </details>
  );
}
