import type { components } from "../../api/schema.gen";

type AgentModel = components["schemas"]["AgentModel"];
type AgentEffort = components["schemas"]["AgentEffort"];

export const models: AgentModel[] = ["claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"];
export const efforts: AgentEffort[] = ["low", "medium", "high", "xhigh", "max"];
