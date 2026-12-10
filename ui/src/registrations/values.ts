export type RenderKind = "plain" | "kustomize" | "helm";

export type RegisterValues = {
  environmentMode: "new" | "existing";
  newEnvironment: string;
  existingEnvironment: string;
  team: string;
  name: string;
  repoURL: string;
  path: string;
  targetRevision: string;
  render: RenderKind;
  /** Comma-separated, as typed. */
  valueFiles: string;
  namespace: string;
};

export const EMPTY_VALUES: RegisterValues = {
  environmentMode: "new",
  newEnvironment: "",
  existingEnvironment: "",
  team: "",
  name: "",
  repoURL: "",
  path: "",
  targetRevision: "",
  render: "plain",
  valueFiles: "",
  namespace: "",
};

export type Normalized = Omit<RegisterValues, "valueFiles"> & { environment: string; valueFiles: string[] };

/** Every text trimmed, `environment` taken from the chosen mode, value files split with empty pieces dropped. */
export function normalize(v: RegisterValues): Normalized {
  const newEnvironment = v.newEnvironment.trim();
  const existingEnvironment = v.existingEnvironment.trim();
  return {
    environmentMode: v.environmentMode,
    newEnvironment,
    existingEnvironment,
    environment: v.environmentMode === "new" ? newEnvironment : existingEnvironment,
    team: v.team.trim(),
    name: v.name.trim(),
    repoURL: v.repoURL.trim(),
    path: v.path.trim(),
    targetRevision: v.targetRevision.trim(),
    render: v.render,
    valueFiles: v.valueFiles
      .split(",")
      .map((f) => f.trim())
      .filter((f) => f !== ""),
    namespace: v.namespace.trim(),
  };
}
