<script lang="ts">
  import { onMount } from "svelte";
  import InstanceDetail from "./lib/InstanceDetail.svelte";
  import Settings from "./lib/Settings.svelte";
  import Dashboard from "./lib/Dashboard.svelte";
  import Stats from "./lib/Stats.svelte";
  import LogView from "./lib/LogView.svelte";
  import { getConfig, saveConfig, startAll, stopAll, startInstance, stopInstance, getPlatform, exportConfig, importConfig, getVersion, openURL } from "./lib/api";
  import { wireEvents, hydrate, statuses, anyRunning, updateInfo } from "./lib/stores";
  import type { Config, Instance, PlatformInfo } from "./lib/types";

  let config: Config = { version: 2, instances: [], logLevel: "info" };
  let platform: PlatformInfo = { os: "", tunSupported: false, isAdmin: false, vaultSupported: false };
  let selectedId = "";
  let saving = false, saveMsg = "", saveErr = "", busy = false;
  let showLog = false;
  type View = "dashboard" | "line" | "stats" | "settings";
  let view: View = "dashboard";

  let appVersion = "";

  onMount(async () => {
    wireEvents();
    try { appVersion = await getVersion(); } catch (_) {}
    try { platform = await getPlatform(); } catch (_) {}
    try {
      config = await getConfig();
      if (config.instances.length) selectedId = config.instances[0].id;
    } catch (e) { saveErr = String(e); }
    hydrate();
  });

  $: statusMap = Object.fromEntries($statuses.map((s) => [s.id, s]));
  $: selected = config.instances.find((i) => i.id === selectedId);
  $: selectedIndex = config.instances.findIndex((i) => i.id === selectedId);

  function stateOf(id: string): string { return statusMap[id]?.state ?? "stopped"; }
  function tone(id: string): string {
    const s = stateOf(id);
    return s === "running" ? "running" : s === "error" ? "error" : (s === "starting" || s === "stopping") ? "busy" : "idle";
  }

  async function save(): Promise<boolean> {
    saving = true; saveMsg = ""; saveErr = "";
    try { await saveConfig(config); saveMsg = "已保存"; setTimeout(() => (saveMsg = ""), 1800); return true; }
    catch (e) { saveErr = String(e); return false; }
    finally { saving = false; }
  }

  function addInstance() {
    const ports = config.instances.map((i) => i.listen.port);
    const port = (ports.length ? Math.max(...ports) : 18079) + 1;
    const n = config.instances.length + 1;
    const id = `instance-${Date.now()}`;
    const inst: Instance = {
      id, name: `线路 ${n}`, enabled: true,
      upstream: { id, type: "ssh", host: "", port: 22, username: "", password: "", privateKey: "", passphrase: "", hostKey: "", credentialId: config.defaultCredentialId ?? "", localIP: "" },
      listen: { host: "127.0.0.1", port, auth: null },
      tun: { enabled: false, name: `SockNet${n}`, address: `10.6.${6 + n}.1`, netmask: "255.255.255.0", dns: "1.1.1.1", mtu: 1500, manualRoute: false },
    };
    config.instances = [...config.instances, inst];
    selectedId = id;
    view = "line";
  }
  function openLine(id: string) { selectedId = id; view = "line"; }

  function removeInstance(id: string) {
    const idx = config.instances.findIndex((i) => i.id === id);
    config.instances = config.instances.filter((i) => i.id !== id);
    if (selectedId === id) selectedId = config.instances[Math.max(0, idx - 1)]?.id ?? "";
    save();
  }

  async function onExport() {
    saveErr = ""; saveMsg = "";
    try {
      const r = await exportConfig();
      if (r.error) saveErr = r.error;
      else if (r.exported) { saveMsg = "已导出"; setTimeout(() => (saveMsg = ""), 2200); }
    } catch (e) { saveErr = String(e); }
  }
  async function onImport() {
    saveErr = ""; saveMsg = "";
    try {
      const r = await importConfig();
      if (r.error) { saveErr = r.error; return; }
      if (!r.imported) return; // cancelled
      config = r.config;
      if (!config.instances.find((i) => i.id === selectedId)) selectedId = config.instances[0]?.id ?? "";
      saveMsg = `已导入 ${config.instances.length} 条线路，请核对后点「保存」`;
      setTimeout(() => (saveMsg = ""), 4000);
    } catch (e) { saveErr = String(e); }
  }

  async function startOne(id: string) { busy = true; try { if (await save()) await startInstance(id); } catch (e) { saveErr = String(e); } finally { busy = false; } }
  async function stopOne(id: string) { busy = true; try { await stopInstance(id); } catch (e) { saveErr = String(e); } finally { busy = false; } }
  async function startEverything() {
    busy = true; saveErr = "";
    try {
      if (!(await save())) return; // save() already set saveErr on failure
      if (!config.instances.some((i) => i.enabled)) {
        saveErr = "没有已启用的线路：请打开线路「高级设置 → 包含在全部启动」，或直接点某条线路的「启动」。";
        return;
      }
      await startAll();
    } catch (e) { saveErr = String(e); }
    finally { busy = false; }
  }
  async function stopEverything() { busy = true; try { await stopAll(); } catch (e) { saveErr = String(e); } finally { busy = false; } }
</script>

<div class="app">
  <div class="topbar">
    <div class="brand">
      <div class="logo">S</div>
      <span class="wordmark">SockNet</span>
      <button class="ver" on:click={() => (view = "settings")} title="当前版本 · 点击查看「关于与更新」">{appVersion || "—"}</button>
    </div>
    {#if $updateInfo.hasUpdate}
      <button class="newver" title="点击打开发布页下载 {$updateInfo.latest}" on:click={() => openURL($updateInfo.url || "")}>
        有新版本 {$updateInfo.latest} ↗
      </button>
    {/if}
    <div class="grow"></div>
    {#if saveMsg}<span class="ok">✓ {saveMsg}</span>{/if}
    <button class="btn" class:active={view === "settings"} on:click={() => (view = view === "settings" ? "dashboard" : "settings")}>设置</button>
    <button class="btn" class:active={showLog} on:click={() => (showLog = !showLog)}>日志</button>
    <button class="btn" on:click={onImport} disabled={busy} title="从 JSON 文件导入配置（导入后需点保存生效）">导入</button>
    <button class="btn" on:click={onExport} disabled={busy} title="把当前配置导出为 JSON 文件（含明文凭据，请妥善保管）">导出</button>
    <button class="btn" on:click={save} disabled={saving}>{saving ? "保存中…" : "保存"}</button>
    {#if $anyRunning}
      <button class="btn btn-danger" on:click={stopEverything} disabled={busy}>全部停止</button>
    {:else}
      <button class="btn btn-primary" on:click={startEverything} disabled={busy || config.instances.length === 0}>全部启动</button>
    {/if}
  </div>

  {#if saveErr}<div class="banner">{saveErr}</div>{/if}

  <div class="body">
    <aside class="sidebar">
      <div class="nav">
        <button class="navbtn" class:active={view === "dashboard"} on:click={() => (view = "dashboard")}>▤ 仪表盘</button>
        <button class="navbtn" class:active={view === "stats"} on:click={() => (view = "stats")}>▦ 统计</button>
      </div>
      <div class="side-label">线路</div>
      <div class="list">
        {#each config.instances as inst (inst.id)}
          <button class="item" class:sel={inst.id === selectedId && view === "line"} on:click={() => openLine(inst.id)}>
            <span class="led" data-tone={tone(inst.id)}></span>
            <span class="itxt">
              <span class="iname">{inst.name || "未命名"}</span>
              <span class="imeta mono">:{inst.listen.port}{inst.upstream.type === "group" ? " · 组" : inst.upstream.type === "chain" ? " · 链" : ""}{inst.upstream.credentialId ? " · 账户" : ""}{inst.tun.enabled ? " · NIC" : ""}</span>
            </span>
            {#if !inst.enabled}<span class="off" title="不参与全部启动">⊘</span>{/if}
          </button>
        {/each}
      </div>
      <button class="add" on:click={addInstance}>+ 添加线路</button>
      <button class="add acct-entry" class:active={view === "settings"} on:click={() => (view = "settings")} title="认证账户、凭据加密，以及版本与更新">
        ⚙ 设置 · 账户{(config.credentials?.length ?? 0) ? `（${config.credentials?.length}）` : ""}
        {#if $updateInfo.hasUpdate}<span class="dot" title="有新版本"></span>{/if}
      </button>
    </aside>

    <section class="main">
      {#if view === "dashboard"}
        <Dashboard {config} {platform} on:openLine={(e) => openLine(e.detail)} />
      {:else if view === "stats"}
        <Stats {config} />
      {:else if view === "settings"}
        <Settings bind:config {platform} />
      {:else if selected}
        {#key selected.id}
          <InstanceDetail
            bind:instance={config.instances[selectedIndex]}
            status={statusMap[selected.id]}
            siblings={config.instances}
            credentials={config.credentials ?? []}
            {platform}
            on:start={(e) => startOne(e.detail)}
            on:stop={(e) => stopOne(e.detail)}
            on:remove={(e) => removeInstance(e.detail)}
            on:manageAccounts={() => (view = "settings")} />
        {/key}
      {:else}
        <div class="empty">
          <div class="empty-icon">🌐</div>
          <p>还没有线路。添加一条，配置你的 SSH / SOCKS5 上游。</p>
          <button class="btn btn-primary" on:click={addInstance}>+ 添加第一条线路</button>
        </div>
      {/if}
    </section>
  </div>

  {#if showLog}
    <div class="drawer"><LogView /></div>
  {/if}
</div>

<style>
  .app { display: flex; flex-direction: column; height: 100%; }
  .topbar {
    display: flex; align-items: center; gap: 10px;
    padding: 12px 18px; border-bottom: 1px solid var(--border);
    background: var(--card); flex: none;
  }
  .brand { display: flex; align-items: center; gap: 10px; }
  .logo { width: 30px; height: 30px; border-radius: 9px; flex: none; background: linear-gradient(140deg, var(--accent), #8b5cf6); color: #fff; font-weight: 800; font-size: 16px; display: grid; place-items: center; }
  .wordmark { font-size: 16px; font-weight: 700; letter-spacing: 0.3px; }
  .ver { background: transparent; border: 1px solid var(--border); border-radius: 6px; color: var(--faint); font-size: 10.5px; padding: 1px 6px; cursor: pointer; }
  .ver:hover { border-color: var(--accent); color: var(--accent); }
  .newver { background: var(--accent-soft); border: 1px solid var(--accent); color: var(--accent); border-radius: 8px; font-size: 11.5px; font-weight: 600; padding: 4px 10px; cursor: pointer; margin-left: 10px; }
  .grow { flex: 1; }
  .ok { color: var(--green); font-size: 12px; }
  .btn.active { border-color: var(--accent); color: var(--accent); }

  .banner { background: var(--red-soft); border-bottom: 1px solid rgba(248,113,113,0.3); color: var(--red); padding: 9px 18px; font-size: 12px; flex: none; }

  .body { display: flex; flex: 1; min-height: 0; }

  .sidebar {
    width: 232px; flex: none; border-right: 1px solid var(--border);
    display: flex; flex-direction: column; padding: 14px 12px; gap: 4px;
    background: var(--card);
    overflow: hidden; /* the list scrolls internally; chrome stays put */
  }
  .nav { display: flex; flex-direction: column; gap: 3px; flex: none; margin-bottom: 8px; }
  .navbtn { display: flex; align-items: center; gap: 8px; width: 100%; background: transparent; border: 1px solid transparent; border-radius: 10px; padding: 9px 11px; cursor: pointer; text-align: left; color: var(--muted); font-size: 13px; font-weight: 600; transition: background 0.12s, color 0.12s; }
  .navbtn:hover { background: var(--card-2); color: var(--text); }
  .navbtn.active { background: var(--accent-soft); border-color: var(--accent); color: var(--accent); }
  .side-label { font-size: 10.5px; font-weight: 700; text-transform: uppercase; letter-spacing: 0.06em; color: var(--faint); padding: 2px 8px 8px; flex: none; }
  /* Only the list scrolls; reserve the scrollbar gutter so items don't shift
     horizontally when the scrollbar appears/disappears. */
  .list { display: flex; flex-direction: column; gap: 3px; flex: 1; min-height: 0; overflow-y: auto; scrollbar-gutter: stable; }
  .item {
    display: flex; align-items: center; gap: 10px; width: 100%;
    background: transparent; border: 1px solid transparent; border-radius: 10px;
    padding: 9px 10px; cursor: pointer; text-align: left; color: var(--text);
    transition: background 0.12s, border-color 0.12s;
  }
  .item:hover { background: var(--card-2); }
  .item.sel { background: var(--accent-soft); border-color: var(--accent); }
  .led { width: 9px; height: 9px; border-radius: 50%; background: var(--faint); flex: none; }
  .led[data-tone="running"] { background: var(--green); box-shadow: 0 0 0 3px var(--green-soft); }
  .led[data-tone="error"] { background: var(--red); box-shadow: 0 0 0 3px var(--red-soft); }
  .led[data-tone="busy"] { background: var(--amber); box-shadow: 0 0 0 3px var(--amber-soft); }
  .itxt { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; }
  .iname { font-size: 13.5px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .imeta { font-size: 11px; color: var(--faint); }
  .off { color: var(--faint); font-size: 13px; }
  .add {
    background: transparent; border: 1px dashed var(--border-strong); color: var(--muted);
    border-radius: 10px; padding: 10px; font-size: 12.5px; font-weight: 600; cursor: pointer;
    margin-top: 6px; flex: none; transition: border-color 0.15s, color 0.15s;
  }
  .add:hover { border-color: var(--accent); color: var(--accent); }
  .acct-entry { margin-top: 4px; }
  .dot { display: inline-block; width: 7px; height: 7px; border-radius: 50%; background: var(--accent); margin-left: 4px; vertical-align: middle; }
  .acct-entry.active { border-color: var(--accent); color: var(--accent); border-style: solid; background: var(--accent-soft); }

  .main { flex: 1; overflow-y: auto; scrollbar-gutter: stable; padding: 20px 22px; min-width: 0; }
  .empty { height: 100%; display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 6px; color: var(--muted); }
  .empty-icon { font-size: 44px; margin-bottom: 6px; }
  .empty p { font-size: 13px; margin: 0 0 14px; }

  .drawer { flex: none; border-top: 1px solid var(--border); background: var(--card); padding: 12px 18px 16px; max-height: 40%; overflow: hidden; }
</style>
