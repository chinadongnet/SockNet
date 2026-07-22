<script lang="ts">
  import { createEventDispatcher } from "svelte";
  import type { Config, Instance, InstanceStatus, PlatformInfo, IPResult } from "./types";
  import { statuses } from "./stores";
  import { copyText, getPublicIP } from "./api";
  import { bytes, uptime } from "./format";

  export let config: Config;
  export let platform: PlatformInfo;

  const dispatch = createEventDispatcher();

  $: byId = Object.fromEntries($statuses.map((s) => [s.id, s]));
  function st(id: string): InstanceStatus | undefined { return byId[id]; }
  function stateOf(id: string): string { return st(id)?.state ?? "stopped"; }
  function toneOf(id: string): string {
    const s = stateOf(id);
    return s === "running" ? "running" : s === "error" ? "error" : (s === "starting" || s === "stopping") ? "busy" : "idle";
  }
  const badge: Record<string, string> = { running: "运行中", starting: "启动中", stopping: "停止中", error: "错误", stopped: "已停止" };
  const upstreamLabel: Record<string, string> = { ssh: "SSH", socks5: "SOCKS5", group: "线路组", direct: "直连" };

  // Overview counts.
  $: total = config.instances.length;
  $: runningCount = $statuses.filter((s) => s.state === "running").length;
  $: enabledCount = config.instances.filter((i) => i.enabled).length;
  $: tunUp = $statuses.filter((s) => s.tunRunning).length;
  $: accountCount = config.credentials?.length ?? 0;

  // The deployed proxy endpoint for a line (host:port with optional auth). The
  // same port speaks both protocols; scheme just labels the URL for the client.
  function proxyURL(inst: Instance, scheme: "http" | "socks5" = "http"): string {
    // Unspecified bind addresses aren't connectable — show the matching loopback.
    let host = inst.listen.host;
    if (host === "0.0.0.0") host = "127.0.0.1";
    else if (host === "::") host = "::1";
    // IPv6 literals must be bracketed to form a valid URL host.
    if (host.includes(":")) host = `[${host}]`;
    const auth = inst.listen.auth ? `${inst.listen.auth.username}:${inst.listen.auth.password}@` : "";
    return `${scheme}://${auth}${host}:${inst.listen.port}`;
  }
  function upstreamText(inst: Instance): string {
    if (inst.upstream.type === "group") {
      const n = inst.upstream.memberIds?.length ?? 0;
      return `线路组 · ${n} 成员`;
    }
    if (inst.upstream.type === "direct") {
      return `直连 · ${inst.upstream.localIP || "本机网络"}`;
    }
    return `${upstreamLabel[inst.upstream.type] ?? inst.upstream.type} · ${inst.upstream.host || "未配置"}`;
  }

  // Copy feedback (per line id).
  let copied = "";
  let copyTimer: ReturnType<typeof setTimeout>;
  async function onCopy(id: string, text: string) {
    const ok = await copyText(text);
    copied = ok ? id : "";
    clearTimeout(copyTimer);
    copyTimer = setTimeout(() => (copied = ""), 1500);
  }

  // Exit-IP lookup, on demand, per line.
  let ips: Record<string, { ip?: string; err?: string; loading?: boolean }> = {};
  async function lookupIP(id: string) {
    ips[id] = { loading: true }; ips = ips;
    try {
      const r: IPResult = await getPublicIP(id);
      ips[id] = r.ip ? { ip: r.ip } : { err: r.error || "获取失败" };
    } catch (e) { ips[id] = { err: String(e) }; }
    ips = ips;
  }

  $: runningInstances = config.instances.filter((i) => stateOf(i.id) === "running");
</script>

<div class="dash">
  <div class="dhead"><h2>仪表盘</h2><p class="sub">配置概览、线路网络状态，以及可复制的本机代理地址。</p></div>

  <!-- 概览 KPI -->
  <div class="kpis">
    <div class="kpi"><span class="kv">{runningCount}<span class="kt"> / {total}</span></span><span class="kl">运行中 / 线路</span></div>
    <div class="kpi"><span class="kv">{enabledCount}</span><span class="kl">已启用（全部启动）</span></div>
    <div class="kpi"><span class="kv">{accountCount}</span><span class="kl">认证账户</span></div>
    <div class="kpi"><span class="kv">{tunUp}</span><span class="kl">全局网卡运行中</span></div>
  </div>

  <!-- 部署的代理 -->
  <section class="card">
    <div class="chead"><h3>部署的代理</h3><span class="hint">同一端口同时支持 HTTP 与 SOCKS5，按客户端需要选一种地址；点地址即复制</span></div>
    {#if runningInstances.length === 0}
      <div class="empty-row">没有正在运行的线路。启动某条线路后，其本机代理地址会显示在这里。</div>
    {:else}
      <div class="proxies">
        {#each runningInstances as inst (inst.id)}
          <div class="proxy">
            <span class="led" data-tone="running"></span>
            <span class="pname">{inst.name || inst.id}</span>
            <button class="url mono" title="点击复制" on:click={() => onCopy(inst.id + ":http", proxyURL(inst))}>{proxyURL(inst)}</button>
            <button class="btn btn-xs" on:click={() => onCopy(inst.id + ":http", proxyURL(inst))}>{copied === inst.id + ":http" ? "已复制 ✓" : "复制"}</button>
            <button class="url mono" title="点击复制" on:click={() => onCopy(inst.id + ":socks", proxyURL(inst, "socks5"))}>{proxyURL(inst, "socks5")}</button>
            <button class="btn btn-xs" on:click={() => onCopy(inst.id + ":socks", proxyURL(inst, "socks5"))}>{copied === inst.id + ":socks" ? "已复制 ✓" : "复制"}</button>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- 网络状态 -->
  <section class="card">
    <div class="chead"><h3>网络状态</h3></div>
    {#if total === 0}
      <div class="empty-row">还没有线路。</div>
    {:else}
      <div class="tbl">
        <div class="tr th">
          <span>线路</span><span>状态</span><span>上游</span><span>监听</span><span>出口 IP</span><span>时长</span>
        </div>
        {#each config.instances as inst (inst.id)}
          <div class="tr">
            <span class="c-name"><button class="linkname" on:click={() => dispatch("openLine", inst.id)} title="编辑此线路">{inst.name || inst.id}</button>{#if inst.tun.enabled}<span class="tag-nic" title="启用了虚拟网卡">NIC</span>{/if}</span>
            <span><span class="pill sm" data-tone={toneOf(inst.id) === "idle" ? "" : toneOf(inst.id)}><span class="led"></span>{badge[stateOf(inst.id)]}</span></span>
            <span class="c-up mono">{upstreamText(inst)}</span>
            <span class="mono">{st(inst.id)?.listenAddr || `:${inst.listen.port}`}</span>
            <span class="c-ip">
              {#if stateOf(inst.id) === "running"}
                {#if ips[inst.id]?.loading}<span class="dim">查询中…</span>
                {:else if ips[inst.id]?.ip}<span class="mono">{ips[inst.id].ip}</span>
                {:else if ips[inst.id]?.err}<span class="err" title={ips[inst.id].err}>失败</span><button class="btn btn-xs" on:click={() => lookupIP(inst.id)}>重试</button>
                {:else}<button class="btn btn-xs" on:click={() => lookupIP(inst.id)}>查询</button>{/if}
              {:else}<span class="dim">—</span>{/if}
            </span>
            <span class="mono">{stateOf(inst.id) === "running" ? uptime(st(inst.id)?.stats.since ?? "") : "—"}</span>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- 配置信息 -->
  <section class="card">
    <div class="chead"><h3>配置信息</h3></div>
    <div class="info">
      <div class="ipair"><span class="ik">凭据加密</span><span class="iv">{config.encryptCredentials ? "已开启（Windows 凭据管理器）" : "关闭（明文存储）"}{platform.vaultSupported ? "" : " · 本平台不支持"}</span></div>
      <div class="ipair"><span class="ik">默认认证账户</span><span class="iv">{config.credentials?.find((c) => c.id === config.defaultCredentialId)?.name || "未设置"}</span></div>
      <div class="ipair"><span class="ik">上游类型分布</span><span class="iv">
        {#each ["ssh","socks5","group","direct"] as t}
          {@const n = config.instances.filter((i) => i.upstream.type === t).length}
          {#if n > 0}<span class="chip">{upstreamLabel[t]} {n}</span>{/if}
        {/each}
      </span></div>
      <div class="ipair"><span class="ik">日志级别</span><span class="iv">{config.logLevel}</span></div>
      <div class="ipair"><span class="ik">管理员权限</span><span class="iv">{platform.isAdmin ? "是（可用全局网卡）" : "否（全局网卡需管理员运行）"}</span></div>
    </div>
  </section>
</div>

<style>
  .dash { display: flex; flex-direction: column; gap: 16px; max-width: 860px; }
  .dhead h2 { font-size: 18px; font-weight: 700; margin: 0 0 4px; }
  .sub { font-size: 12.5px; color: var(--muted); margin: 0; }

  .kpis { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; }
  .kpi { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 14px 16px; display: flex; flex-direction: column; gap: 4px; }
  .kv { font-size: 26px; font-weight: 700; color: var(--text); line-height: 1; }
  .kt { font-size: 15px; font-weight: 600; color: var(--faint); }
  .kl { font-size: 11.5px; color: var(--muted); }

  .card { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 14px 16px; }
  .chead { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; margin-bottom: 10px; }
  .chead h3 { font-size: 14px; font-weight: 700; margin: 0; }
  .hint { font-size: 11px; color: var(--faint); }
  .empty-row { font-size: 12.5px; color: var(--muted); padding: 8px 0; }

  .proxies { display: flex; flex-direction: column; gap: 8px; }
  .proxy { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .led { width: 9px; height: 9px; border-radius: 50%; background: var(--faint); flex: none; }
  .led[data-tone="running"] { background: var(--green); box-shadow: 0 0 0 3px var(--green-soft); }
  .pname { font-size: 12.5px; font-weight: 600; min-width: 90px; }
  .url { flex: 1 1 220px; text-align: left; background: var(--input); border: 1px solid var(--border); border-radius: 8px; padding: 8px 11px; color: var(--text); font-size: 12.5px; cursor: pointer; user-select: all; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .url:hover { border-color: var(--accent); }

  .tbl { display: flex; flex-direction: column; font-size: 12.5px; }
  .tr { display: grid; grid-template-columns: 1.4fr 0.9fr 1.8fr 1.3fr 1.2fr 0.8fr; gap: 10px; align-items: center; padding: 8px 0; border-top: 1px solid var(--border); }
  .tr.th { color: var(--faint); font-size: 11px; text-transform: uppercase; letter-spacing: 0.04em; border-top: none; }
  .c-name { font-weight: 600; display: flex; align-items: center; gap: 6px; }
  .linkname { background: none; border: none; color: var(--text); font-weight: 600; font-size: 12.5px; cursor: pointer; padding: 0; }
  .linkname:hover { color: var(--accent); text-decoration: underline; }
  .tag-nic { font-size: 9.5px; color: var(--accent); border: 1px solid var(--accent); border-radius: 5px; padding: 0 4px; }
  .c-up, .c-ip { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .pill.sm { font-size: 10.5px; padding: 2px 8px; }
  .pill.sm .led { width: 6px; height: 6px; box-shadow: none; }
  .dim { color: var(--faint); } .err { color: var(--red); }

  .info { display: grid; grid-template-columns: 1fr 1fr; gap: 10px 24px; }
  .ipair { display: flex; flex-direction: column; gap: 3px; }
  .ik { font-size: 10.5px; color: var(--faint); text-transform: uppercase; letter-spacing: 0.03em; }
  .iv { font-size: 12.5px; color: var(--text); }
  .chip { display: inline-block; font-size: 11px; background: var(--input); border: 1px solid var(--border); border-radius: 6px; padding: 1px 7px; margin-right: 5px; }
</style>
