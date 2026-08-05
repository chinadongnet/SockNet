<script lang="ts">
  import { createEventDispatcher, onMount } from "svelte";
  import type { Config, Instance, InstanceStatus, PlatformInfo, IPResult, SpeedResult, NetAdapter } from "./types";
  import { statuses } from "./stores";
  import { copyText, getPublicIP, runSpeedTest, listNetAdapters } from "./api";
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
  const upstreamLabel: Record<string, string> = { ssh: "SSH", socks5: "SOCKS5", group: "线路组", direct: "直连", chain: "链式" };

  // Overview counts.
  $: total = config.instances.length;
  $: runningCount = $statuses.filter((s) => s.state === "running").length;
  $: enabledCount = config.instances.filter((i) => i.enabled).length;
  $: tunUp = $statuses.filter((s) => s.tunRunning).length;
  $: accountCount = config.credentials?.length ?? 0;

  // Local adapters, for the NIC panel and the copy-with-this-IP picker.
  let adapters: NetAdapter[] = [];
  let adaptersErr = "";
  let loadingAdapters = false;
  async function loadAdapters() {
    loadingAdapters = true; adaptersErr = "";
    try { adapters = await listNetAdapters(); }
    catch (e) { adaptersErr = String(e); }
    finally { loadingAdapters = false; }
  }
  onMount(loadAdapters);

  // Addresses offered as a host replacement when copying. Loopback adapters are
  // skipped (127.0.0.1 is already the default rendering) and so are link-local
  // addresses, which no client outside this machine can reach.
  const linkLocal = (ip: string) => ip.startsWith("169.254.") || ip.toLowerCase().startsWith("fe80:");
  $: hostChoices = adapters
    .filter((a) => a.up && !a.loopback)
    .flatMap((a) => [...a.ipv4, ...a.ipv6].map((cidr) => ({ ip: cidr.split("/")[0], nic: a.name })))
    .filter((c) => !linkLocal(c.ip));
  // "" = keep each line's own listen address.
  let hostOverride = "";
  // A line only answers on an overridden IP if it binds all addresses.
  function bindsAll(inst: Instance): boolean {
    return inst.listen.host === "0.0.0.0" || inst.listen.host === "::" || inst.listen.host === "";
  }
  $: overrideWarn = hostOverride !== "" && runningInstances.some((i) => !bindsAll(i));

  // The deployed proxy endpoint for a line (host:port with optional auth). The
  // same port speaks both protocols; scheme just labels the URL for the client.
  function proxyURL(inst: Instance, scheme: "http" | "socks5" = "http", override = hostOverride): string {
    // Unspecified bind addresses aren't connectable — show the matching loopback.
    let host = override || inst.listen.host;
    if (host === "0.0.0.0" || host === "") host = "127.0.0.1";
    else if (host === "::") host = "::1";
    // IPv6 literals must be bracketed to form a valid URL host.
    if (host.includes(":")) host = `[${host}]`;
    const auth = inst.listen.auth ? `${inst.listen.auth.username}:${inst.listen.auth.password}@` : "";
    return `${scheme}://${auth}${host}:${inst.listen.port}`;
  }

  // Which scheme(s) the "copy all" button emits.
  let copyScheme: "http" | "socks5" | "both" = "http";
  function urlsFor(inst: Instance): string[] {
    if (copyScheme === "both") return [proxyURL(inst, "http"), proxyURL(inst, "socks5")];
    return [proxyURL(inst, copyScheme)];
  }
  async function copyAll() {
    const text = runningInstances.flatMap(urlsFor).join("\n");
    if (!text) return;
    await onCopy("__all__", text);
  }

  // Speed test: latency + download per line. Run sequentially so the lines don't
  // compete for the same uplink and report each other's contention as slowness.
  let speeds: Record<string, { loading?: boolean; r?: SpeedResult; err?: string }> = {};
  let testingAll = false, testDone = 0, testTotal = 0, cancelTests = false;
  async function testOne(id: string) {
    speeds[id] = { loading: true }; speeds = speeds;
    try {
      const r = await runSpeedTest(id);
      speeds[id] = r.error && !r.downloadMbps ? { err: r.error } : { r };
    } catch (e) { speeds[id] = { err: String(e) }; }
    speeds = speeds;
  }
  // Narrowed accessor for the template (guarded by `speeds[id]?.r`).
  function speedOf(id: string): SpeedResult {
    return speeds[id]?.r ?? { downloadMbps: 0, latencyMs: 0, bytes: 0 };
  }
  async function testAll() {
    if (testingAll) { cancelTests = true; return; }
    const list = runningInstances.map((i) => i.id);
    testingAll = true; cancelTests = false; testDone = 0; testTotal = list.length;
    speeds = {};
    try {
      for (const id of list) {
        if (cancelTests) break;
        await testOne(id);
        testDone++;
      }
    } finally { testingAll = false; cancelTests = false; }
  }
  function upstreamText(inst: Instance): string {
    if (inst.upstream.type === "group") {
      const n = inst.upstream.memberIds?.length ?? 0;
      return `线路组 · ${n} 成员`;
    }
    if (inst.upstream.type === "direct") {
      return `直连 · ${inst.upstream.localIP || "本机网络"}`;
    }
    if (inst.upstream.type === "chain") {
      const n = inst.upstream.memberIds?.length ?? 0;
      return `链式 · ${n} 跳`;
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

  <!-- 本机网卡 -->
  <section class="card">
    <div class="chead">
      <h3>本机网卡</h3>
      <span class="hint">当前设备的网卡与 IP 地址；点 IP 即复制
        <button class="btn btn-xs" on:click={loadAdapters} disabled={loadingAdapters}>{loadingAdapters ? "刷新中…" : "刷新"}</button>
      </span>
    </div>
    {#if adaptersErr}
      <div class="empty-row err">读取网卡失败：{adaptersErr}</div>
    {:else if adapters.length === 0}
      <div class="empty-row">{loadingAdapters ? "读取中…" : "没有检测到网卡。"}</div>
    {:else}
      <div class="nics">
        {#each adapters as ad (ad.index + ":" + ad.name)}
          <div class="nic" class:down={!ad.up}>
            <span class="led" data-tone={ad.up ? "running" : ""}></span>
            <span class="nname" title={`#${ad.index}${ad.mac ? " · " + ad.mac : ""} · MTU ${ad.mtu}`}>
              {ad.name}
              {#if ad.loopback}<span class="tag">回环</span>{/if}
              {#if !ad.up}<span class="tag">未启用</span>{/if}
            </span>
            <span class="naddrs">
              {#each [...ad.ipv4, ...ad.ipv6] as cidr}
                {@const ip = cidr.split("/")[0]}
                <button class="ipchip mono" title="点击复制 {ip}" on:click={() => onCopy("nic:" + cidr, ip)}>
                  {copied === "nic:" + cidr ? "已复制 ✓" : cidr}
                </button>
              {:else}
                <span class="dim">无地址</span>
              {/each}
            </span>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- 部署的代理 -->
  <section class="card">
    <div class="chead"><h3>部署的代理</h3><span class="hint">同一端口同时支持 HTTP 与 SOCKS5，按客户端需要选一种地址；点地址即复制</span></div>
    {#if runningInstances.length === 0}
      <div class="empty-row">没有正在运行的线路。启动某条线路后，其本机代理地址会显示在这里。</div>
    {:else}
      <div class="ptools">
        <label class="tool">地址
          <select bind:value={hostOverride}>
            <option value="">线路监听地址（默认）</option>
            {#each hostChoices as c}
              <option value={c.ip}>{c.ip} · {c.nic}</option>
            {/each}
          </select>
        </label>
        <label class="tool">复制协议
          <select bind:value={copyScheme}>
            <option value="http">HTTP</option>
            <option value="socks5">SOCKS5</option>
            <option value="both">两种都要</option>
          </select>
        </label>
        <button class="btn btn-xs" on:click={copyAll}>{copied === "__all__" ? "已复制 ✓" : `复制全部（${runningInstances.length}）`}</button>
        <div class="grow"></div>
        <button class="btn btn-xs" on:click={testAll}>
          {testingAll ? `测速中 ${testDone}/${testTotal}（点击停止）` : "一键测速"}
        </button>
      </div>
      {#if overrideWarn}
        <div class="warn">部分线路只监听了指定地址（非 0.0.0.0），换成网卡 IP 后其它设备仍连不上；请在线路设置里把监听地址改为 0.0.0.0。</div>
      {/if}
      <div class="proxies">
        {#each runningInstances as inst (inst.id)}
          <div class="proxy">
            <span class="led" data-tone="running"></span>
            <span class="pname">
              {inst.name || inst.id}
              {#if hostOverride && !bindsAll(inst)}<span class="tag warn-tag" title="该线路只监听 {inst.listen.host}，此地址可能连不上">⚠</span>{/if}
            </span>
            <button class="url mono" title="点击复制" on:click={() => onCopy(inst.id + ":http", proxyURL(inst))}>{proxyURL(inst)}</button>
            <button class="btn btn-xs" on:click={() => onCopy(inst.id + ":http", proxyURL(inst))}>{copied === inst.id + ":http" ? "已复制 ✓" : "复制"}</button>
            <button class="url mono" title="点击复制" on:click={() => onCopy(inst.id + ":socks", proxyURL(inst, "socks5"))}>{proxyURL(inst, "socks5")}</button>
            <button class="btn btn-xs" on:click={() => onCopy(inst.id + ":socks", proxyURL(inst, "socks5"))}>{copied === inst.id + ":socks" ? "已复制 ✓" : "复制"}</button>
            <span class="speed">
              {#if speeds[inst.id]?.loading}<span class="dim">测速中…</span>
              {:else if speeds[inst.id]?.r}
                {@const r = speedOf(inst.id)}
                <b>{r.downloadMbps.toFixed(1)}</b> Mbps<span class="dim"> · {r.latencyMs}ms</span>
              {:else if speeds[inst.id]?.err}<span class="err" title={speeds[inst.id].err}>失败</span>
              {:else}<button class="btn btn-xs" on:click={() => testOne(inst.id)} disabled={testingAll}>测速</button>{/if}
            </span>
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
        {#each ["ssh","socks5","group","chain","direct"] as t}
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
  .ptools { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 10px; }
  .tool { display: flex; align-items: center; gap: 6px; font-size: 11.5px; color: var(--muted); }
  .tool select { background: var(--input); border: 1px solid var(--border); border-radius: 8px; color: var(--text); font-size: 12px; padding: 5px 7px; max-width: 240px; }
  .ptools .grow { flex: 1; }
  .warn { font-size: 11.5px; color: var(--amber); background: var(--amber-soft); border-radius: 8px; padding: 6px 9px; margin-bottom: 10px; }
  .warn-tag { color: var(--amber); border-color: var(--amber); }
  .speed { font-size: 12px; min-width: 96px; text-align: right; }

  .nics { display: flex; flex-direction: column; gap: 7px; }
  .nic { display: flex; align-items: baseline; gap: 10px; font-size: 12.5px; }
  .nic.down { opacity: 0.55; }
  .nname { font-weight: 600; min-width: 150px; display: flex; align-items: center; gap: 5px; }
  .naddrs { display: flex; flex-wrap: wrap; gap: 6px; min-width: 0; }
  .ipchip { background: var(--input); border: 1px solid var(--border); border-radius: 7px; padding: 2px 8px; font-size: 11.5px; color: var(--text); cursor: pointer; }
  .ipchip:hover { border-color: var(--accent); color: var(--accent); }
  .tag { font-size: 9.5px; color: var(--faint); border: 1px solid var(--border-strong); border-radius: 5px; padding: 0 4px; }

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
