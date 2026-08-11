// Single integration point with the Wails-generated bindings. The bindings under
// ../../wailsjs are produced by `wails dev` / `wails build`.
import * as App from "../../wailsjs/go/app/App";
import { EventsOn, ClipboardSetText } from "../../wailsjs/runtime/runtime";
import type {
  Config, InstanceStatus, TestResult, UpstreamConfig, LogEntry,
  PlatformInfo, IPResult, SpeedResult, ExportResult, ImportResult, NetInterface,
  NetAdapter, FlowRecord, FlowSummaryPage, UpdateInfo,
} from "./types";

export function getConfig(): Promise<Config> {
  return App.GetConfig() as Promise<Config>;
}
export function saveConfig(cfg: Config): Promise<void> {
  return App.SaveConfig(cfg as any) as Promise<void>;
}
export function startAll(): Promise<void> {
  return App.StartAll() as Promise<void>;
}
export function stopAll(): Promise<void> {
  return App.StopAll() as Promise<void>;
}
export function startInstance(id: string): Promise<void> {
  return App.StartInstance(id) as Promise<void>;
}
export function stopInstance(id: string): Promise<void> {
  return App.StopInstance(id) as Promise<void>;
}
export function getInstances(): Promise<InstanceStatus[]> {
  return App.GetInstances() as Promise<InstanceStatus[]>;
}
export function testUpstream(u: UpstreamConfig): Promise<TestResult> {
  return App.TestUpstream(u as any) as Promise<TestResult>;
}
export function getRecentLogs(n: number): Promise<LogEntry[]> {
  return App.GetRecentLogs(n) as Promise<LogEntry[]>;
}
export function getPlatform(): Promise<PlatformInfo> {
  return App.GetPlatform() as Promise<PlatformInfo>;
}
export function listNetInterfaces(): Promise<NetInterface[]> {
  return App.ListNetInterfaces() as Promise<NetInterface[]>;
}
export function listNetAdapters(): Promise<NetAdapter[]> {
  return App.ListNetAdapters() as Promise<NetAdapter[]>;
}
export function getTunRoutePlan(id: string): Promise<string[]> {
  return App.GetTunRoutePlan(id) as Promise<string[]>;
}
export function getPublicIP(id: string): Promise<IPResult> {
  return App.GetPublicIP(id) as Promise<IPResult>;
}
export function runSpeedTest(id: string): Promise<SpeedResult> {
  return App.RunSpeedTest(id) as Promise<SpeedResult>;
}
// Chain hop probes: hop >= 0 measures the k-th hop dialed directly from the local
// machine; hop === -1 measures the whole chain. Both build a throwaway upstream,
// so the line need not be running.
export function runHopSpeedTest(id: string, hop: number): Promise<SpeedResult> {
  return (App as any).RunHopSpeedTest(id, hop) as Promise<SpeedResult>;
}
export function getHopPublicIP(id: string, hop: number): Promise<IPResult> {
  return (App as any).GetHopPublicIP(id, hop) as Promise<IPResult>;
}
// Version + update check. GetUpdateStatus is cached (no network); CheckUpdate
// hits the GitHub API and also emits "update:result".
export function getVersion(): Promise<string> {
  return App.GetVersion() as Promise<string>;
}
export function getUpdateStatus(): Promise<UpdateInfo> {
  return App.GetUpdateStatus() as Promise<UpdateInfo>;
}
export function checkUpdate(): Promise<UpdateInfo> {
  return App.CheckUpdate() as Promise<UpdateInfo>;
}
// openURL opens a link in the system browser (http/https only, enforced in Go).
export function openURL(url: string): Promise<void> {
  return App.OpenURL(url) as Promise<void>;
}
export function exportConfig(): Promise<ExportResult> {
  return App.ExportConfig() as Promise<ExportResult>;
}
export function importConfig(): Promise<ImportResult> {
  return App.ImportConfig() as Promise<ImportResult>;
}
// Detail statistics (opt-in per-connection log; see FlowRecord).
export function setDetailStats(on: boolean): Promise<void> {
  return App.SetDetailStats(on) as Promise<void>;
}
export function getDetailStats(limit: number): Promise<FlowRecord[]> {
  return App.GetDetailStats(limit) as Promise<FlowRecord[]>;
}
// Cumulative per-destination (host:port) aggregates — independent of the
// detail ring's eviction; memory only, cleared with the detail records.
// Filtering, sorting (sortBy: count|up|down|total|last), and truncation happen
// backend-side so a huge summary is never serialized in full every poll.
export function getDetailSummary(limit: number, sortBy: string, desc: boolean, filter: string): Promise<FlowSummaryPage> {
  return App.GetDetailSummary(limit, sortBy, desc, filter) as Promise<FlowSummaryPage>;
}
// Persists the cap on distinct destinations the summary tracks (0 = default).
export function setDetailSummaryMax(n: number): Promise<void> {
  return App.SetDetailSummaryMax(n) as Promise<void>;
}
export function clearDetailStats(): Promise<void> {
  return App.ClearDetailStats() as Promise<void>;
}
// Clears the backend log ring, which retains destination hosts from proxy
// activity independently of the detail-statistics toggle.
export function clearLogs(): Promise<void> {
  return App.ClearLogs() as Promise<void>;
}
export function onEvent<T>(name: string, cb: (data: T) => void): void {
  EventsOn(name, cb as (...args: any[]) => void);
}
// copyText copies via the Wails clipboard, falling back to the browser API.
export async function copyText(text: string): Promise<boolean> {
  try {
    const ok = await ClipboardSetText(text);
    if (ok) return true;
  } catch (_) { /* fall through */ }
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch (_) {
    return false;
  }
}
