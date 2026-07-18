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
  type: string; // "socks5" | "ssh"
  host: string;
  port: number;
  username?: string;
  password?: string;
  privateKey?: string;
  passphrase?: string;
  hostKey?: string;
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
  upstream: UpstreamConfig;
  listen: ListenConfig;
  tun: TunConfig;
}

export interface Config {
  version: number;
  instances: Instance[];
  logLevel: string;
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

export interface LogEntry {
  time: string;
  level: string;
  msg: string;
}
