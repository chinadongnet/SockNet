import { writable, derived } from "svelte/store";
import { onEvent, getInstances, getRecentLogs, getUpdateStatus } from "./api";
import type { InstanceStatus, LogEntry, UpdateInfo } from "./types";

export const statuses = writable<InstanceStatus[]>([]);
export const logs = writable<LogEntry[]>([]);
// Result of the release check: filled by hydrate (cached backend result) and
// refreshed by the "update:result" event when a check finishes.
export const updateInfo = writable<UpdateInfo>({ current: "", hasUpdate: false });

// True if any instance is running or transitioning.
export const anyRunning = derived(statuses, ($s) =>
  $s.some((i) => i.state === "running" || i.state === "starting" || i.state === "stopping")
);

const MAX_LOGS = 800;

function pushLog(entry: LogEntry) {
  logs.update((cur) => {
    const next = [...cur, entry];
    return next.length > MAX_LOGS ? next.slice(next.length - MAX_LOGS) : next;
  });
}

// wireEvents subscribes to backend event streams. Call once at app startup.
export function wireEvents() {
  onEvent<InstanceStatus[]>("instances:update", (d) => statuses.set(d || []));
  onEvent<LogEntry>("proxy:log", (d) => pushLog(d));
  onEvent<UpdateInfo>("update:result", (d) => { if (d) updateInfo.set(d); });
}

// hydrate pulls current status + recent logs on startup.
export async function hydrate() {
  try {
    statuses.set(await getInstances());
  } catch (_) { /* backend not ready */ }
  try {
    logs.set(await getRecentLogs(200));
  } catch (_) { /* ignore */ }
  // Cached check result: the startup check may have finished before the UI
  // subscribed to its event.
  try {
    updateInfo.set(await getUpdateStatus());
  } catch (_) { /* ignore */ }
}

// statusFor returns the live status for an instance id (or a stopped default).
export function statusFor(list: InstanceStatus[], id: string): InstanceStatus | undefined {
  return list.find((s) => s.id === id);
}
