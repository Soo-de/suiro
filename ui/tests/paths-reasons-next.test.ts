import { describe, expect, it } from "vitest";
import { advice, orderByLevel, reasonLabel, type Levels } from "../src/lib/reasons";
import { fixture } from "./environments-helpers";

const testPathsTable = fixture("reasons").items as { code: string; level: string }[];
const testPathsLevels: Levels = new Map(testPathsTable.map((r) => [r.code, r.level]));

const testPathsNext: [string, string][] = [
  ["policy-enforcement-unknown", "Ask your Suiro admin to set networkPolicyEnforcement in the cluster profile."],
  ["host-network", "Remove hostNetwork from the pod if it is not needed; Suiro cannot decide these paths while it is set."],
  ["standalone-pod", "Run the pod through a controller such as a Deployment."],
  ["policy-kind-unsupported", "Check the Calico, Cilium or cluster-wide policies that apply here; Suiro does not evaluate them."],
  [
    "namespace-labels-unknown",
    "Declare the namespace with its labels in a registered repository, or ask your Suiro admin to add them to the cluster profile.",
  ],
  ["namespace-labels-conflict", "Declare the namespace in one source, or give it the same labels in both."],
  ["service-port-mismatch", "Give the Service the same port number as the container."],
  [
    "pod-addresses-unknown",
    "Ask your Suiro admin to set podCIDRs in the cluster profile. If it is set, the ipBlock covers only part of the pod addresses; select the pods with a podSelector instead.",
  ],
  [
    "ipblock-pod-match-unknown",
    "Ask your Suiro admin to set ipBlockAppliesToPods in the cluster profile, or select the pods with a podSelector.",
  ],
];

describe("reason next steps", () => {
  it.each(testPathsNext)("%s", (code, next) => {
    expect(reasonLabel(code)).toHaveProperty("next", next);
  });

  it("gives no next step to partial-level codes", () => {
    const partial = testPathsTable.filter((r) => r.level === "partial").map((r) => r.code);
    expect(partial).toContain("workload-kind-unsupported");
    for (const code of partial) expect(reasonLabel(code)).not.toHaveProperty("next");
  });

  it("returns a catalog cause", () => {
    expect(reasonLabel("render-failed")).toHaveProperty(
      "cause",
      "A file is not valid YAML, or Helm or Kustomize stopped with an error; the location below names it.",
    );
    expect(reasonLabel("render-failed")).toHaveProperty("next", "Fix the file shown below.");
  });

  it("keeps an unknown code to its label only", () => {
    expect(reasonLabel("future-code")).toStrictEqual({ label: "future-code" });
  });
});

describe("orderByLevel", () => {
  it("puts input, partial, gate, then the rest, keeping the given order inside each", () => {
    const codes = [
      "source-stale",
      "standalone-pod",
      "workload-kind-unsupported",
      "render-failed",
      "host-network",
      "host-port",
      "object-invalid",
      "aws-controller-effect",
    ];
    expect(orderByLevel(testPathsLevels, codes)).toEqual([
      "render-failed",
      "object-invalid",
      "workload-kind-unsupported",
      "aws-controller-effect",
      "standalone-pod",
      "host-network",
      "source-stale",
      "host-port",
    ]);
  });

  it("puts a code missing from the level table with the input-level codes", () => {
    expect(testPathsLevels.has("future-code")).toBe(false);
    const codes = ["standalone-pod", "workload-kind-unsupported", "render-failed", "future-code", "object-invalid"];
    expect(orderByLevel(testPathsLevels, codes)).toEqual([
      "render-failed",
      "future-code",
      "object-invalid",
      "workload-kind-unsupported",
      "standalone-pod",
    ]);
  });

  it("keeps an empty list", () => {
    expect(orderByLevel(testPathsLevels, [])).toEqual([]);
  });
});

describe("advice", () => {
  it("needs only a cause and a next step", () => {
    expect(advice({ cause: "C.", next: "N." })).toBe("C. N.");
    expect(advice({ next: "N." })).toBe("N.");
    expect(advice({})).toBeUndefined();
  });
});
