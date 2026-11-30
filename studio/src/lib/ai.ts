// AI features the studio may offer (PRD AI-2, AI-3, AI-6), and which
// items have unsaved machine translations (their save is flagged).
import { createSignal } from "solid-js";
import { get } from "./api.ts";

export type AIFeature = { enabled: boolean; provider?: string; kind?: string; model?: string };
export type AIStatus = { assistant: AIFeature; translation: AIFeature; blocked_collections: string[]; monthly_budget: number | null; used_this_month: number };

const [status, setStatus] = createSignal<AIStatus | undefined>();
export { status as aiStatus };

// The assistant drawer is mounted once for the whole studio, so page
// changes keep the conversation.
const [assistantOpen, setAssistantOpen] = createSignal(false);
export { assistantOpen, setAssistantOpen };

export async function loadAIStatus() {
  try { setStatus(await get<AIStatus>("/ai/status")); } catch { setStatus(undefined); }
}

const assisted = new Set<string>();
export const markAIAssisted = (collection: string, key: string) => assisted.add(`${collection}/${key}`);
/** Headers for a save: flags AI-assisted changes once, then forgets them. */
export function aiSaveHeaders(collection: string, key: string | undefined): Record<string, string> | undefined {
  if (!key || !assisted.has(`${collection}/${key}`)) return undefined;
  assisted.delete(`${collection}/${key}`);
  return { "X-AI-Assisted": "translation" };
}
