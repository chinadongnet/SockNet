<script lang="ts">
  import { createEventDispatcher, onMount, onDestroy } from "svelte";
  import { testUpstream, getPublicIP, runSpeedTest, getTunRoutePlan, listNetInterfaces } from "./api";
  import type { Instance, InstanceStatus, PlatformInfo, TestResult, IPResult, SpeedResult, Credential, NetInterface } from "./types";
  import { bytes, uptime } from "./format";

  export let instance: Instance;
  export let status: InstanceStatus | undefined = undefined;
  export let platform: PlatformInfo;
  export let siblings: Instance[] = []; // all lines, for group member selection
  export let credentials: Credential[] = []; // reusable auth accounts

  const dispatch = createEventDispatcher();

  let sshAuthMode: "password" | "key" = instance.upstream.privateKey ? "key" : "password";
  let advanced = false;

  $: state = status?.state ?? "stopped";
  $: running = state === "running";
  $: busy = state === "starting" || state === "stopping";
  $: tone = running ? "running" : state === "error" ? "error" : busy ? "busy" : "idle";
  $: badge = state === "running" ? "运行中" : state === "starting" ? "启动中" : state === "stopping" ? "停止中" : state === "error" ? "错误" : "已停止";

  let now = Date.now();
  let timer: ReturnType<typeof setInterval>;
  onMount(() => { timer = setInterval(() => (now = Date.now()), 1000); });
  onDestroy(() => clearInterval(timer));

  let ifaces: NetInterface[] = [];
  onMount(async () => { try { ifaces = await listNetInterfaces(); } catch (_) {} });
  function setLocalIP(ip: string) { instance.upstream.localIP = ip; instance = instance; }
  let uptimeText = "";
  $: { now; uptimeText = uptime(status?.stats.since ?? ""); }

  let testing = false, testMsg = "", testErr = "";
  async function onTest() {
    testing = true; testMsg = ""; testErr = "";
    try { const r: TestResult = await testUpstream(instance.upstream); if (r.ok) testMsg = `连接成功 · ${r.latencyMs} ms`; else testErr = r.error || "测试失败"; }
    catch (e) { testErr = String(e); } finally { testing = false; }
  }
  function setType(t: "socks5" | "ssh" | "group" | "direct") {
    instance.upstream.type = t;
    if (t === "ssh" && (instance.upstream.port === 1080 || !instance.upstream.port)) instance.upstream.port = 22;
    if (t === "socks5" && (instance.upstream.port === 22 || !instance.upstream.port)) instance.upstream.port = 1080;
    if (t === "group" || t === "direct") {
      // Groups aggregate other lines; direct egress has no server — neither
      // uses this line's own auth, so clear it (no obsolete secrets persisted).
      instance.upstream.username = "";
      instance.upstream.password = "";
      instance.upstream.privateKey = "";
      instance.upstream.passphrase = "";
      instance.upstream.hostKey = "";
      instance.upstream.credentialId = "";
      if (!instance.upstream.port) instance.upstream.port = 1; // unused; keep schema happy
    }
    if (t === "group") {
      if (!instance.upstream.strategy) instance.upstream.strategy = "failover";
      if (!instance.upstream.memberIds) instance.upstream.memberIds = [];
    } else {
      // Leaving group mode: drop group-only fields.
      instance.upstream.strategy = "";
      instance.upstream.memberIds = [];
    }
    if (t === "direct") {
      instance.upstream.host = "";
      instance.tun.enabled = false; // TUN would loop direct egress traffic back into itself
    }
    instance = instance;
  }
  function setStrategy(s: string) {
    instance.upstream.strategy = s;
    instance = instance;
  }
  function toggleMember(id: string, on: boolean) {
    const cur = instance.upstream.memberIds ?? [];
    instance.upstream.memberIds = on ? [...cur.filter((m) => m !== id), id] : cur.filter((m) => m !== id);
    instance = instance;
  }
  $: memberCandidates = siblings.filter((s) => s.id !== instance.id && s.upstream.type !== "group");
  // Selected member IDs that no longer point at a valid sibling (line deleted or
  // converted to a group). Shown so the user can uncheck them — otherwise the
  // config stays invalid and unsavable with no way to fix it in the UI.
  $: staleMemberIds = (instance.upstream.memberIds ?? []).filter(
    (id) => !memberCandidates.some((c) => c.id === id)
  );
  function setAuthMode(m: "password" | "key") {
    sshAuthMode = m;
    if (m === "password") { instance.upstream.privateKey = ""; instance.upstream.passphrase = ""; }
    instance = instance;
  }
  function setCredential(id: string) {
    instance.upstream.credentialId = id;
    // Using an account: drop inline secrets so nothing stale is stored; the
    // account supplies password/key/passphrase (and username, if it has one).
    if (id) { instance.upstream.password = ""; instance.upstream.privateKey = ""; instance.upstream.passphrase = ""; }
    instance = instance;
  }
  $: usingCred = !!instance.upstream.credentialId;
  $: selectedCred = credentials.find((c) => c.id === instance.upstream.credentialId) ?? null;
  function toggleLocalAuth(on: boolean) { instance.listen.auth = on ? { username: "", password: "" } : null; instance = instance; }

  type BindMode = "local" | "lan" | "custom";
  let bindMode: BindMode =
    instance.listen.host === "0.0.0.0" ? "lan" : instance.listen.host === "127.0.0.1" ? "local" : "custom";
  function setBindMode(m: BindMode) {
    bindMode = m;
    if (m === "local") instance.listen.host = "127.0.0.1";
    else if (m === "lan") instance.listen.host = "0.0.0.0";
    instance = instance;
  }

  let ip = "", ipErr = "", loadingIP = false, ipFetched = false;
  $: if (!running) { ipFetched = false; ip = ""; ipErr = ""; speed = null; speedErr = ""; }
  $: if (running && !ipFetched) { ipFetched = true; refreshIP(); }
  async function refreshIP() {
    loadingIP = true; ipErr = "";
    try { const r: IPResult = await getPublicIP(instance.id); if (r.ip) ip = r.ip; else ipErr = r.error || "获取失败"; }
    catch (e) { ipErr = String(e); } finally { loadingIP = false; }
  }
  let speed: SpeedResult | null = null, speedErr = "", testingSpeed = false;
  async function onSpeedTest() {
    testingSpeed = true; speedErr = ""; speed = null;
    try { const r: SpeedResult = await runSpeedTest(instance.id); if (r.error && !r.downloadMbps) speedErr = r.error; else speed = r; }
    catch (e) { speedErr = String(e); } finally { testingSpeed = false; }
  }

  let routePlan: string[] = [], planFetched = false;
  $: if (running && instance.tun.enabled && !planFetched) { planFetched = true; refreshPlan(); }
  $: if (!running) planFetched = false;
  async function refreshPlan() { try { const p = await getTunRoutePlan(instance.id); if (p && p.length) routePlan = p; } catch (_) {} }
  $: shownSteps = routePlan.length ? routePlan : [
    `route add <上游服务器IP> mask 255.255.255.255 <默认网关> metric 1`,
    `route add 0.0.0.0 mask 128.0.0.0 ${instance.tun.address} metric 5 if <网卡索引>`,
    `route add 128.0.0.0 mask 128.0.0.0 ${instance.tun.address} metric 5 if <网卡索引>`,
  ];
  $: canTest = isDirect
    ? true
    : isGroup
    ? (instance.upstream.memberIds?.length ?? 0) > 0
    : usingCred
    ? !!instance.upstream.host
    : !!instance.upstream.host && (instance.upstream.type === "socks5" ||
      (!!instance.upstream.username && (sshAuthMode === "key" ? !!instance.upstream.privateKey : !!instance.upstream.password)));
  $: isSSH = instance.upstream.type === "ssh";
  $: isGroup = instance.upstream.type === "group";
  $: isDirect = instance.upstream.type === "direct";
</script>

<div class="detail">
  <div class="dhead">
    <span class="led" data-tone={tone}></span>
    <input class="name" bind:value={instance.name} disabled={running} placeholder="线路名称" />
    <span class="pill" data-tone={tone === "idle" ? "" : tone}><span class="led"></span>{badge}</span>
    <span class="grow"></span>
    {#if running}
      <button class="btn btn-danger" on:click={() => dispatch("stop", instance.id)} disabled={busy}>停止</button>
    {:else}
      <button class="btn btn-primary" on:click={() => dispatch("start", instance.id)} disabled={busy}>启动</button>
    {/if}
    <button class="btn iconbtn" title="删除线路" on:click={() => dispatch("remove", instance.id)} disabled={running}>✕</button>
  </div>

  {#if state === "error" && status?.error}<div class="alert">{status.error}</div>{/if}

  {#if running}
    <div class="metrics">
      <div class="stat wide"><span class="k">公网出口 IP</span>
        <span class="v mono">
          {#if loadingIP}<span class="dim">获取中…</span>
          {:else if ip}{ip}<button class="btn btn-xs relf" on:click={refreshIP}>刷新</button>
          {:else}<span class="err">{ipErr || "—"}</span><button class="btn btn-xs relf" on:click={refreshIP}>重试</button>{/if}
        </span>
      </div>
      <div class="stat"><span class="k">监听</span><span class="v mono">{status?.listenAddr}</span></div>
      <div class="stat"><span class="k">连接</span><span class="v">{status?.stats.activeConns}<span class="dim"> / {status?.stats.totalConns}</span></span></div>
      <div class="stat"><span class="k">上行 / 下行</span><span class="v">↑{bytes(status?.stats.bytesUp ?? 0)} ↓{bytes(status?.stats.bytesDown ?? 0)}</span></div>
      <div class="stat"><span class="k">时长</span><span class="v mono">{uptimeText}</span></div>
      <div class="stat"><span class="k">测速</span>
        <span class="v">
          {#if testingSpeed}<span class="dim">测速中…</span>
          {:else if speed}<b>{speed.downloadMbps.toFixed(1)}</b> Mbps <span class="dim">· {speed.latencyMs}ms</span>
          {:else if speedErr}<span class="err">失败</span>{/if}
          <button class="btn btn-xs relf" on:click={onSpeedTest} disabled={testingSpeed}>{testingSpeed ? "…" : "测速"}</button>
        </span>
      </div>
    </div>
  {/if}

  <div class="panel">
    <!-- 上游 -->
    <div class="sec">
      <div class="sechead">
        <span class="tag">上游</span>
        <div class="seg sm">
          <button class:active={!isSSH && !isGroup && !isDirect} on:click={() => setType("socks5")} disabled={running}>SOCKS5</button>
          <button class:active={isSSH} on:click={() => setType("ssh")} disabled={running}>SSH 隧道</button>
          <button class:active={isGroup} on:click={() => setType("group")} disabled={running}>线路组</button>
          <button class:active={isDirect} on:click={() => setType("direct")} disabled={running} title="不经过远程服务器，把本机某块网卡的网络出口发布为代理">直连</button>
        </div>
      </div>
      {#if isGroup}
        <div class="field"><span class="lbl">策略</span>
          <div class="seg sm full">
            <button class:active={(instance.upstream.strategy ?? "failover") === "failover"} on:click={() => setStrategy("failover")} disabled={running} title="按顺序使用成员线路，失败时自动切换到下一条">故障转移</button>
            <button class:active={instance.upstream.strategy === "race"} on:click={() => setStrategy("race")} disabled={running} title="每个连接同时尝试多条线路，最快建立者胜出（加速）">竞速</button>
            <button class:active={instance.upstream.strategy === "roundrobin"} on:click={() => setStrategy("roundrobin")} disabled={running} title="连接轮流分配到各成员线路（负载均衡）">负载均衡</button>
          </div>
        </div>
        <div class="field"><span class="lbl">成员线路（按顺序作为优先级）</span>
          {#if memberCandidates.length === 0 && staleMemberIds.length === 0}
            <div class="note warn-note">还没有可加入的线路 —— 先创建 SSH / SOCKS5 线路，再回来把它们加入组。</div>
          {:else}
            <div class="members">
              {#each memberCandidates as cand (cand.id)}
                <label class="member">
                  <input type="checkbox"
                    checked={instance.upstream.memberIds?.includes(cand.id) ?? false}
                    on:change={(e) => toggleMember(cand.id, e.currentTarget.checked)}
                    disabled={running} />
                  <span class="mname">{cand.name || cand.id}</span>
                  <span class="mmeta mono">{cand.upstream.type === "ssh" ? "SSH" : cand.upstream.type === "direct" ? "直连" : "SOCKS5"} · {cand.upstream.type === "direct" ? (cand.upstream.localIP || "本机") : (cand.upstream.host || "未配置")}</span>
                </label>
              {/each}
              {#each staleMemberIds as id (id)}
                <label class="member stale">
                  <input type="checkbox" checked on:change={(e) => toggleMember(id, e.currentTarget.checked)} disabled={running} />
                  <span class="mname">{id}</span>
                  <span class="mmeta mono">已失效 —— 取消勾选以移除</span>
                </label>
              {/each}
            </div>
          {/if}
        </div>
      {:else if isDirect}
        <div class="note cred-note">直连模式：不经过远程服务器，把本机的网络出口发布为 HTTP / SOCKS5 代理。多网卡（多宽带）机器可为每块网卡各建一条直连线路、各占一个端口，即可同时输出多个代理。</div>
        <label class="field"><span class="lbl">出口网卡（此代理的流量从哪块网卡出去，默认按系统路由表）</span>
          <select class="credsel" value={instance.upstream.localIP ?? ""} on:change={(e) => setLocalIP(e.currentTarget.value)} disabled={running}>
            <option value="">自动（按系统路由表）</option>
            {#each ifaces as f (f.ip)}<option value={f.ip}>{f.ip} — {f.name}</option>{/each}
            {#if instance.upstream.localIP && !ifaces.some((f) => f.ip === instance.upstream.localIP)}
              <option value={instance.upstream.localIP}>{instance.upstream.localIP}（已保存，当前不在网卡列表）</option>
            {/if}
          </select>
        </label>
      {:else}
      <div class="grid gcols">
        <label class="field g-host"><span class="lbl">服务器 IP / 主机</span>
          <input bind:value={instance.upstream.host} disabled={running} placeholder={isSSH ? "server.example.com" : "127.0.0.1"} /></label>
        <label class="field g-port"><span class="lbl">端口</span><input type="number" bind:value={instance.upstream.port} disabled={running} /></label>
      </div>

      <!-- 认证账户下拉：选中则用统一账户，隐藏内联凭据 -->
      <div class="field">
        <div class="lblrow"><span class="lbl">认证账户</span>
          <button class="linkbtn" on:click={() => dispatch("manageAccounts")} type="button">管理账户</button></div>
        <select class="credsel" value={instance.upstream.credentialId ?? ""} on:change={(e) => setCredential(e.currentTarget.value)} disabled={running}>
          <option value="">自定义（本线路单独填写）</option>
          {#each credentials as c (c.id)}<option value={c.id}>{c.name || c.id}{c.username ? `（${c.username}）` : ""}</option>{/each}
        </select>
      </div>

      {#if usingCred}
        {#if selectedCred}
          <div class="note cred-note">使用账户 <b>{selectedCred.name || selectedCred.id}</b>：{selectedCred.username ? `以 ${selectedCred.username} 登录，` : ""}{selectedCred.privateKey ? "证书" : selectedCred.password ? "密码" : "凭据未填写"}。凭据在「设置 · 认证账户」中修改。</div>
        {:else}
          <div class="note warn-note">引用的账户已不存在，请重新选择或改为「自定义」。</div>
        {/if}
        {#if isSSH && selectedCred && !selectedCred.username}
          <label class="field"><span class="lbl">登录用户名（此账户未设用户名，按线路填写）</span>
            <input bind:value={instance.upstream.username} disabled={running} placeholder="root" autocomplete="off" /></label>
        {/if}
      {:else if isSSH}
        <div class="grid gcols">
          <label class="field g-host"><span class="lbl">账户</span><input bind:value={instance.upstream.username} disabled={running} placeholder="root" autocomplete="off" /></label>
          <div class="field g-port"><span class="lbl">登录</span>
            <div class="seg sm full">
              <button class:active={sshAuthMode === "password"} on:click={() => setAuthMode("password")} disabled={running}>密码</button>
              <button class:active={sshAuthMode === "key"} on:click={() => setAuthMode("key")} disabled={running}>证书</button>
            </div>
          </div>
        </div>
        {#if sshAuthMode === "password"}
          <label class="field"><span class="lbl">密码</span><input type="password" bind:value={instance.upstream.password} disabled={running} autocomplete="off" /></label>
        {:else}
          <label class="field"><span class="lbl">私钥 / 证书（PEM 内容或本地文件路径）</span>
            <textarea rows="4" bind:value={instance.upstream.privateKey} disabled={running} spellcheck="false" placeholder={"-----BEGIN OPENSSH PRIVATE KEY-----\n...\n或  C:\\Users\\me\\.ssh\\id_ed25519"}></textarea></label>
        {/if}
      {/if}
      {/if}
      <div class="prow">
        <button class="btn btn-sm" on:click={onTest} disabled={testing || !canTest}>{testing ? "测试中…" : "测试上游"}</button>
        {#if isGroup && !testMsg && !testErr}<span class="dim">测试使用已保存的成员配置，改动后请先保存</span>{/if}
        {#if testMsg}<span class="ok">✓ {testMsg}</span>{/if}
        {#if testErr}<span class="err">{testErr}</span>{/if}
      </div>
    </div>

    <!-- 服务器备注 -->
    <div class="sec compact">
      <div class="cline"><span class="tag">备注（服务器信息，可选）</span></div>
      <textarea class="note" rows="2" bind:value={instance.note} placeholder="系统 / 已装服务 / 备用 IP 等，仅记录，不影响连接" spellcheck="false"></textarea>
    </div>

    <!-- 本地代理端口 + 虚拟网卡（紧凑行） -->
    <div class="sec compact">
      <div class="cline">
        <span class="tag">本地代理端口 <span class="tagmeta">同端口支持 HTTP + SOCKS5</span></span>
        <input class="portin" type="number" bind:value={instance.listen.port} disabled={running} />
      </div>
      <div class="cline">
        <span class="tag">监听地址</span>
        <div class="seg sm">
          <button class:active={bindMode === "local"} on:click={() => setBindMode("local")} disabled={running} title="绑定 127.0.0.1，仅本机可访问">仅本机</button>
          <button class:active={bindMode === "lan"} on:click={() => setBindMode("lan")} disabled={running} title="绑定 0.0.0.0，局域网内其他主机可访问">局域网</button>
          <button class:active={bindMode === "custom"} on:click={() => setBindMode("custom")} disabled={running} title="绑定本机指定网卡的 IP">指定 IP</button>
        </div>
      </div>
      {#if bindMode === "custom"}
        <div class="cline sub">
          <span class="lbl">绑定 IP（本机某网卡地址）</span>
          <input class="ipin wide" bind:value={instance.listen.host} disabled={running} placeholder="192.168.1.100" />
        </div>
      {/if}
      {#if instance.listen.host !== "127.0.0.1"}
        <div class="note warn-note">代理将对网络上其他主机开放（Windows 可能弹出防火墙授权）。建议在「高级设置」中开启本地代理认证。</div>
      {/if}
      <div class="cline">
        <span class="tag">虚拟网卡（全局代理）</span>
        <label class="switch" title={isDirect ? "直连线路不支持全局模式：默认路由会把直连出口的流量绕回虚拟网卡形成回环" : ""}>
          <input type="checkbox" bind:checked={instance.tun.enabled} disabled={running || !platform.tunSupported || isDirect} /><span class="slider"></span></label>
      </div>
      {#if isDirect}<div class="note warn-note">直连线路不支持虚拟网卡/全局模式（会形成路由回环）。</div>{/if}
      {#if instance.tun.enabled && platform.tunSupported}
        {#if !platform.isAdmin}<div class="note warn-note">⚠ 需以管理员身份运行，且程序目录需有 <code class="mono">wintun.dll</code>。</div>{/if}
        <div class="cline sub">
          <span class="lbl">网卡 IP</span>
          <input class="ipin" bind:value={instance.tun.address} disabled={running} />
        </div>
      {:else if !platform.tunSupported && instance.tun.enabled}
        <div class="note err-note">当前系统（{platform.os}）此构建不支持虚拟网卡，仅 Windows 可用。</div>
      {/if}
    </div>

    <!-- 高级 -->
    <div class="sec compact">
      <div class="cline">
        <span class="tag">高级设置</span>
        <label class="switch"><input type="checkbox" bind:checked={advanced} /><span class="slider"></span></label>
      </div>

      {#if advanced}
        <div class="adv">
          {#if isSSH}
            {#if sshAuthMode === "key" && !usingCred}
              <label class="field"><span class="lbl">私钥密码（若加密）</span><input type="password" bind:value={instance.upstream.passphrase} disabled={running} autocomplete="off" /></label>
            {/if}
            <label class="field"><span class="lbl">主机指纹 SHA256（防中间人，留空不校验）</span><input bind:value={instance.upstream.hostKey} disabled={running} placeholder="SHA256:…" autocomplete="off" /></label>
          {:else if !isGroup && !isDirect && !usingCred}
            <div class="grid">
              <label class="field"><span class="lbl">SOCKS5 用户名（可选）</span><input bind:value={instance.upstream.username} disabled={running} autocomplete="off" /></label>
              <label class="field"><span class="lbl">SOCKS5 密码（可选）</span><input type="password" bind:value={instance.upstream.password} disabled={running} autocomplete="off" /></label>
            </div>
          {/if}

          {#if !isGroup && !isDirect}
            <label class="field"><span class="lbl">出口网卡（连接上游使用的本地网卡，多网卡机器可指定走哪块网）</span>
              <select class="credsel" value={instance.upstream.localIP ?? ""} on:change={(e) => setLocalIP(e.currentTarget.value)} disabled={running}>
                <option value="">自动（按系统路由表）</option>
                {#each ifaces as f (f.ip)}<option value={f.ip}>{f.ip} — {f.name}</option>{/each}
                {#if instance.upstream.localIP && !ifaces.some((f) => f.ip === instance.upstream.localIP)}
                  <option value={instance.upstream.localIP}>{instance.upstream.localIP}（已保存，当前不在网卡列表）</option>
                {/if}
              </select>
            </label>
          {/if}

          <div class="cline sub">
            <span class="lbl">本地代理认证</span>
            <label class="switch"><input type="checkbox" checked={!!instance.listen.auth} on:change={(e) => toggleLocalAuth(e.currentTarget.checked)} disabled={running} /><span class="slider"></span></label>
          </div>
          {#if instance.listen.auth}
            <div class="grid">
              <label class="field"><span class="lbl">用户名</span><input bind:value={instance.listen.auth.username} disabled={running} autocomplete="off" /></label>
              <label class="field"><span class="lbl">密码</span><input type="password" bind:value={instance.listen.auth.password} disabled={running} autocomplete="off" /></label>
            </div>
          {/if}

          {#if instance.tun.enabled && platform.tunSupported}
            <div class="grid">
              <label class="field"><span class="lbl">网卡名称</span><input bind:value={instance.tun.name} disabled={running} /></label>
              <label class="field"><span class="lbl">网卡 DNS</span><input bind:value={instance.tun.dns} disabled={running} /></label>
            </div>
            <div class="cline sub">
              <span class="lbl">自动接管系统路由（关闭 = 手动）</span>
              <label class="switch"><input type="checkbox" checked={!instance.tun.manualRoute} on:change={(e) => { instance.tun.manualRoute = !e.currentTarget.checked; instance = instance; }} disabled={running} /><span class="slider"></span></label>
            </div>
            {#if instance.tun.manualRoute}
              <div class="steps">
                <div class="lbl">路由步骤{routePlan.length ? "（当前实际命令）" : "（示例）"}：</div>
                {#each shownSteps as line}<div class="cmd mono">{line}</div>{/each}
              </div>
            {/if}
          {/if}

          <label class="cline sub incl">
            <span class="lbl">包含在「全部启动」中</span>
            <span class="switch"><input type="checkbox" bind:checked={instance.enabled} /><span class="slider"></span></span>
          </label>
        </div>
      {/if}
    </div>
  </div>
</div>

<style>
  .detail { display: flex; flex-direction: column; gap: 14px; max-width: 620px; }
  .dhead { display: flex; align-items: center; gap: 11px; }
  .led { width: 10px; height: 10px; border-radius: 50%; background: var(--faint); flex: none; }
  .led[data-tone="running"] { background: var(--green); box-shadow: 0 0 0 4px var(--green-soft); }
  .led[data-tone="error"] { background: var(--red); box-shadow: 0 0 0 4px var(--red-soft); }
  .led[data-tone="busy"] { background: var(--amber); box-shadow: 0 0 0 4px var(--amber-soft); }
  .pill .led { box-shadow: none; }
  .name { background: transparent; border: 1px solid transparent; border-radius: 8px; color: var(--text); font-size: 18px; font-weight: 700; padding: 5px 9px; max-width: 260px; width: auto; }
  .name:hover:not(:disabled), .name:focus { border-color: var(--border); background: var(--input); box-shadow: none; }
  .grow { flex: 1; }
  .iconbtn { color: var(--muted); padding: 8px 11px; }
  .alert { background: var(--red-soft); border: 1px solid rgba(248,113,113,0.3); color: var(--red); border-radius: var(--radius-sm); padding: 10px 13px; font-size: 12px; }

  .metrics { display: flex; flex-wrap: wrap; gap: 14px 24px; padding: 14px 16px; background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); }
  .stat { display: flex; flex-direction: column; gap: 4px; }
  .stat .k { font-size: 10px; color: var(--faint); text-transform: uppercase; letter-spacing: 0.04em; }
  .stat .v { font-size: 13px; color: var(--text); font-weight: 500; }
  .stat .v b { font-size: 15px; }
  .stat.wide .v { font-weight: 700; font-size: 14px; }
  .relf { margin-left: 8px; vertical-align: middle; }
  .dim { color: var(--faint); } .err { color: var(--red); font-size: 12px; } .ok { color: var(--green); font-size: 12px; }

  .panel { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 4px 18px; }
  .sec { padding: 15px 0; }
  .sec + .sec { border-top: 1px solid var(--border); }
  .sec.compact { padding: 12px 0; }
  .sechead { display: flex; align-items: center; justify-content: space-between; margin-bottom: 13px; }
  .tag { font-size: 12.5px; font-weight: 700; color: var(--text); }

  .grid { display: grid; grid-template-columns: 1fr 1fr; gap: 11px 14px; margin-bottom: 11px; }
  .grid.gcols { grid-template-columns: 1fr 120px; }
  .field { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--muted); }
  .field + .field { margin-top: 11px; }
  .lbl { font-size: 11.5px; color: var(--muted); }
  input, textarea { padding: 8px 10px; font-size: 13px; }
  textarea { font-size: 12px; }
  .seg.sm button { padding: 5px 11px; font-size: 12px; }
  .seg.sm.full { display: flex; } .seg.sm.full button { flex: 1; }

  .cline { display: flex; align-items: center; justify-content: space-between; gap: 12px; padding: 4px 0; }
  .cline.sub { padding-top: 10px; }
  .cline.incl { cursor: pointer; }
  .cline .tag { font-weight: 600; }
  .tagmeta { font-size: 10.5px; font-weight: 500; color: var(--faint); margin-left: 6px; }
  .portin, .ipin { width: 120px; text-align: center; }
  .ipin.wide { width: 160px; }
  .prow { display: flex; align-items: center; gap: 12px; margin-top: 12px; }

  .adv { margin-top: 8px; padding-top: 12px; border-top: 1px dashed var(--border); }
  .adv .grid:last-child { margin-bottom: 0; }

  .note { font-size: 12px; border-radius: var(--radius-sm); padding: 8px 11px; margin: 8px 0; line-height: 1.5; }
  .note code { padding: 1px 5px; border-radius: 4px; background: var(--input); }
  .warn-note { background: var(--amber-soft); border: 1px solid rgba(251,191,36,0.3); color: var(--amber); }
  .err-note { background: var(--red-soft); border: 1px solid rgba(248,113,113,0.3); color: var(--red); }

  .note { width: 100%; resize: vertical; font-size: 12px; }
  .lblrow { display: flex; align-items: center; justify-content: space-between; }
  .linkbtn { background: none; border: none; color: var(--accent); font-size: 11.5px; cursor: pointer; padding: 0; }
  .linkbtn:hover { text-decoration: underline; }
  .credsel { width: 100%; padding: 8px 10px; font-size: 13px; }
  .cred-note { background: var(--accent-soft); border: 1px solid var(--accent); color: var(--text); }

  .members { display: flex; flex-direction: column; gap: 4px; }
  .member { display: flex; align-items: center; gap: 9px; padding: 7px 10px; border: 1px solid var(--border); border-radius: 8px; background: var(--input); cursor: pointer; font-size: 12.5px; }
  .member:hover { border-color: var(--border-strong); }
  .member.stale { border-color: rgba(248,113,113,0.4); }
  .member.stale .mname { color: var(--red); }
  .member input { width: auto; }
  .mname { font-weight: 600; color: var(--text); }
  .mmeta { font-size: 11px; color: var(--faint); margin-left: auto; }

  .steps { margin-top: 10px; }
  .steps .lbl { margin-bottom: 6px; }
  .cmd { background: var(--input); border: 1px solid var(--border); border-radius: 6px; padding: 6px 9px; margin: 5px 0; color: var(--text); font-size: 11px; white-space: pre-wrap; word-break: break-all; user-select: all; }
</style>
