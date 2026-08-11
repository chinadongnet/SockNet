// TypeScript mirrors of the Go DTOs crossing the Wails boundary.

export interface BasicAuth {
  username: string;
  password: string;
}

export interface ListenConfig {
  host: string;
  port: number;
  auth?: BasicAuth | null;
}

export interface UpstreamConfig {
  id: string;
  type: string; // "socks5" | "ssh" | "direct" | "group" | "chain"
  host: string;
  port: number;
  username?: string;
  password?: string;
  privateKey?: string;
  passphrase?: string;
  hostKey?: string;
  // credentialId: reference a reusable auth account instead of inline credentials
  credentialId?: string;
  // localIP: bind outbound connections to this local NIC address ("" = auto)
  localIP?: string;
  // composite-specific: aggregate other lines by ID.
  //   group — members for failover / racing / balancing (order = priority)
  //   chain — ordered hops (memberIds order = jump order; strategy unused)
  strategy?: string; // group only: "failover" | "race" | "roundrobin"
  memberIds?: string[];
}

// Credential is a reusable auth account (username + password and/or private key).
export interface Credential {
  id: string;
  name: string;
  username?: string;
  password?: string;
  privateKey?: string;
  passphrase?: string;
}

export interface TunConfig {
  enabled: boolean;
  name: string;
  address: string;
  netmask: string;
  dns: string;
  mtu: number;
  manualRoute: boolean;
}

export interface Instance {
  id: string;
  name: string;
  enabled: boolean;
  note?: string;
  upstream: UpstreamConfig;
  listen: ListenConfig;
  tun: TunConfig;
}

export interface Config {
  version: number;
  instances: Instance[];
  logLevel: string;
  credentials?: Credential[];
  defaultCredentialId?: string;
  encryptCredentials?: boolean;
  detailStats?: boolean;
  // detailSummaryMax: cap on distinct destinations the detail summary tracks.
  // 0/absent = backend default (10000); backend clamps to a hard ceiling.
  detailSummaryMax?: number;
  // disableUpdateCheck: skip the automatic GitHub release check at startup
  // (stored inverted so the check is on by default).
  disableUpdateCheck?: boolean;
  vaultNamespace?: string;
  // speedTestURL / ipCheckURL: optional custom probe targets (tried before the
  // built-in defaults). Useful when the proxy exits domestically and the default
  // international targets are unreachable.
  speedTestURL?: string;
  ipCheckURL?: string;
}

// UpdateInfo is the result of a GitHub release check. `current` is always set;
// `checkedAt` is empty until a check has run.
export interface UpdateInfo {
  current: string;
  latest?: string;
  hasUpdate: boolean;
  url?: string;
  notes?: string;
  publishedAt?: string;
  checkedAt?: string;
  error?: string;
}

// FlowRecord is one connection in the opt-in detail statistics log. `ip` is empty
// when the destination IP is not knowable locally (a SOCKS5/SSH upstream resolves
// the name remotely); `url`/`method`/`status` are set for plain HTTP only, since
// a CONNECT tunnel's contents are encrypted.
export interface FlowRecord {
  id: number;
  line: string;
  proto: string;
  client: string;
  host: string;
  port: number;
  ip: string;
  method?: string;
  url?: string;
  status?: number;
  bytesUp: number;
  bytesDown: number;
  start: string;
  durationMs: number;
  active: boolean;
  err?: string;
}

// FlowSummary is the cumulative aggregate for one destination host:port. It is
// independent of the detail ring's eviction: totals keep growing until cleared
// or the app exits (memory only). `first`/`last` are the earliest/latest
// connection start times; the `overflow` row (empty host) collects every
// destination first seen after the configured group cap was reached.
export interface FlowSummary {
  host: string;
  port: number;
  count: number;
  active: number;
  errors: number;
  bytesUp: number;
  bytesDown: number;
  first: string;
  last: string;
  overflow?: boolean;
}

// FlowSummaryPage is one backend-sorted, filtered, truncated page of the
// summary: `total` counts all tracked destinations, `matched` those passing
// the filter, `rows` at most the requested limit of them.
export interface FlowSummaryPage {
  total: number;
  matched: number;
  rows: FlowSummary[];
}

export interface StatsSnapshot {
  state: string;
  activeConns: number;
  totalConns: number;
  bytesUp: number;
  bytesDown: number;
  upstreamState: string;
  since: string;
}

export interface InstanceStatus {
  id: string;
  name: string;
  enabled: boolean;
  state: string; // stopped|starting|running|stopping|error
  listenAddr: string;
  error?: string;
  stats: StatsSnapshot;
  tunEnabled: boolean;
  tunRunning: boolean;
  startedAt?: string;
}

export interface PlatformInfo {
  os: string;
  tunSupported: boolean;
  isAdmin: boolean;
  vaultSupported: boolean;
}

export interface TestResult {
  ok: boolean;
  latencyMs: number;
  error?: string;
}

export interface IPResult {
  ip: string;
  error?: string;
}

export interface SpeedResult {
  downloadMbps: number;
  latencyMs: number;
  bytes: number;
  error?: string;
}

export interface ExportResult {
  exported: boolean;
  path?: string;
  error?: string;
}

export interface ImportResult {
  imported: boolean;
  path?: string;
  config: Config;
  error?: string;
}

// NetInterface is one local NIC address offered as an upstream egress bind IP.
export interface NetInterface {
  name: string;
  ip: string;
}

// NetAdapter is one local adapter with all of its addresses (dashboard NIC panel).
// Addresses are in CIDR form, e.g. "192.168.21.150/24".
export interface NetAdapter {
  name: string;
  index: number;
  mac: string;
  mtu: number;
  up: boolean;
  loopback: boolean;
  ipv4: string[];
  ipv6: string[];
}

export interface LogEntry {
  time: string;
  level: string;
  msg: string;
}
