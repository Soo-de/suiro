import { describe, expect, it } from "vitest";
import type { Path } from "../src/api/types";
import { endpointIndex } from "../src/lib/endpoints";
import { reasonLabel } from "../src/lib/reasons";
import { pathKeyText, whyOf } from "../src/pages/paths/model";
import { fixture } from "./environments-helpers";

const testPathsMasked = endpointIndex(fixture("analysis-13"));
const testPathsPlacement = (): Path =>
  (fixture("paths-13-page").items as Path[]).find((p) => p.verdict === "placement" && p.key.source === "external-private")!;
const fakePathsRow = (extra: Partial<Path>): Path => ({
  key: {
    source: "external-private",
    destination: "k8s:apps/Deployment/default/web",
    ports: { protocol: "tcp", from: 80, to: 80 },
  },
  verdict: "unknown",
  ...extra,
});

describe("whyOf", () => {
  it("counts the allowed address ranges of the split end", () => {
    const row = testPathsPlacement();
    expect(row.outcomes).toBe("PBBBBB");
    expect(whyOf(row, testPathsMasked)?.text).toBe("Allowed from 1 of 6 address ranges of external-private");
  });

  it("stops before 'of' when no end has more than one class", () => {
    const row = fakePathsRow({
      verdict: "placement",
      outcomes: "PB",
      key: {
        source: "k8s:apps/Deployment/default/web",
        destination: "k8s:apps/Deployment/default/web",
        ports: { protocol: "tcp", from: 80, to: 80 },
      },
    });
    expect(whyOf(row, testPathsMasked)?.text).toBe("Allowed from 1 of 2 address ranges");
  });

  it("shows the first reason and how many more, with one title line each", () => {
    const got = whyOf(fakePathsRow({ reasons: ["policy-kind-unsupported", "workload-kind-unsupported"] }), testPathsMasked)!;
    expect(got.text).toBe("Policy kind unsupported +1");
    const lines = got.title.split("\n");
    expect(lines).toHaveLength(2);
    for (const [i, code] of ["policy-kind-unsupported", "workload-kind-unsupported"].entries()) {
      const r = reasonLabel(code);
      expect(lines[i]).toBe(`${r.label}: ${r.title}`);
    }
  });

  it("shows nothing for an allow path", () => {
    expect(whyOf(fakePathsRow({ verdict: "allow" }), testPathsMasked)).toBeUndefined();
  });

  it("shows an unknown code as it is, its title the label alone", () => {
    expect(whyOf(fakePathsRow({ reasons: ["future-code"] }), testPathsMasked)).toEqual({
      text: "future-code",
      title: "future-code",
    });
  });

  it("shows the reason, not 'Allowed from', for mixed outcomes on a non-placement path", () => {
    const got = whyOf(
      fakePathsRow({ verdict: "unknown", outcomes: "PUBBBB", reasons: ["namespace-labels-unknown"] }),
      testPathsMasked,
    );
    expect(got?.text).toBe("Namespace labels unknown");
  });
});

describe("pathKeyText", () => {
  it("reads source → destination : ports", () => {
    expect(pathKeyText(fakePathsRow({}).key)).toBe("external-private → k8s:apps/Deployment/default/web : tcp/80");
  });
});
