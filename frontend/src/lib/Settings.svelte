<script lang="ts">
  import type { Config, Credential, PlatformInfo } from "./types";
  import { checkUpdate, openURL } from "./api";
  import { updateInfo } from "./stores";

  export let config: Config;
  export let platform: PlatformInfo;

  // Where to send the user when there is no release URL to open yet.
  const releasesPage = "https://github.com/chinadongnet/SockNet/releases/latest";

  let checking = false;
  async function onCheckUpdate() {
    checking = true;
    try { updateInfo.set(await checkUpdate()); }
    catch (e) { updateInfo.update((u) => ({ ...u, error: String(e) })); }
    finally { checking = false; }
  }
  function localTime(iso?: string): string {
    if (!iso) return "";
    const t = new Date(iso);
    return Number.isNaN(t.getTime()) ? "" : t.toLocaleString();
  }

  // Ensure the arrays exist so binding is stable.
  $: if (!config.credentials) config.credentials = [];

  let selectedId = "";
  $: creds = config.credentials ?? [];
  $: selected = creds.find((c) => c.id === selectedId) ?? null;

  function addAccount() {
    const id = `acct-${Date.now()}`;
    const n = creds.length + 1;
    const c: Credential = { id, name: `账户 ${n}`, username: "", password: "", privateKey: "", passphrase: "" };
    config.credentials = [...creds, c];
    // First account added becomes the default automatically.
    if (!config.defaultCredentialId) config.defaultCredentialId = id;
    selectedId = id;
  }

  function removeAccount(id: string) {
    const next = creds.filter((c) => c.id !== id);
    config.credentials = next;
    if (config.defaultCredentialId === id) config.defaultCredentialId = next[0]?.id ?? "";
    // Detach any line still pointing at the removed account (falls back to inline).
    for (const inst of config.instances) {
      if (inst.upstream.credentialId === id) inst.upstream.credentialId = "";
    }
    config = config;
    if (selectedId === id) selectedId = next[0]?.id ?? "";
  }

  function usersOf(c: Credential): string {
    const kind = c.privateKey ? "证书" : c.password ? "密码" : "未填凭据";
    return `${c.username || "（用户名随线路）"} · ${kind}`;
  }

  // How many lines use each account, so deletion is informed.
  function usageCount(id: string): number {
    return config.instances.filter((i) => i.upstream.credentialId === id).length;
  }
</script>

<div class="settings">
  <div class="shead">
    <h2>设置</h2>
    <p class="sub">认证账户、凭据加密，以及版本与更新。</p>
  </div>

  <div class="seclabel">
    <h3>认证账户</h3>
    <p class="sub">统一维护可复用的登录凭据（用户名 + 密码 / 证书）。在配置线路时下拉选用，改一处、多线路生效。</p>
  </div>

  <div class="cols">
    <aside class="clist">
      {#each creds as c (c.id)}
        <button class="citem" class:sel={c.id === selectedId} on:click={() => (selectedId = c.id)}>
          <span class="ci-main">
            <span class="ci-name">{c.name || "未命名账户"}</span>
            <span class="ci-meta mono">{usersOf(c)}</span>
          </span>
          {#if config.defaultCredentialId === c.id}<span class="def" title="新建线路默认使用">默认</span>{/if}
        </button>
      {/each}
      <button class="add" on:click={addAccount}>+ 新建账户</button>
    </aside>

    <section class="cdetail">
      {#if selected}
        {#key selected.id}
          <div class="frow">
            <input class="acct-name" bind:value={selected.name} placeholder="账户名称（仅用于识别）" />
            <span class="grow"></span>
            <button class="btn iconbtn" title="删除账户" on:click={() => selected && removeAccount(selected.id)}>✕</button>
          </div>

          {#if usageCount(selected.id) > 0}
            <div class="note">当前有 {usageCount(selected.id)} 条线路在使用此账户，修改会同时影响它们。</div>
          {/if}

          <label class="field"><span class="lbl">用户名（留空则由各线路自填）</span>
            <input bind:value={selected.username} placeholder="root / jiang / administrator" autocomplete="off" /></label>

          <label class="field"><span class="lbl">密码（用密码登录时填）</span>
            <input type="password" bind:value={selected.password} autocomplete="off" /></label>

          <label class="field"><span class="lbl">私钥 / 证书（PEM 内容或本地文件路径）</span>
            <textarea rows="4" bind:value={selected.privateKey} spellcheck="false"
              placeholder={"-----BEGIN OPENSSH PRIVATE KEY-----\n...\n或  C:\\Users\\me\\.ssh\\id_ed25519"}></textarea></label>

          <label class="field"><span class="lbl">私钥密码（若私钥已加密）</span>
            <input type="password" bind:value={selected.passphrase} autocomplete="off" /></label>

          <label class="cline">
            <span class="lbl">设为默认账户（新建线路自动选用）</span>
            <input type="checkbox" checked={config.defaultCredentialId === selected.id}
              on:change={(e) => { if (selected) { config.defaultCredentialId = e.currentTarget.checked ? selected.id : ""; config = config; } }} />
          </label>
        {/key}
      {:else}
        <div class="empty">
          <p>还没有认证账户。新建一个，把常用的 SSH 密钥或密码配置一次，之后各线路下拉选用即可。</p>
          <button class="btn btn-primary" on:click={addAccount}>+ 新建第一个账户</button>
        </div>
      {/if}
    </section>
  </div>

  <section class="about">
    <div class="ahead"><h3>关于与更新</h3></div>
    <div class="arow">
      <span class="cur">当前版本 <b class="mono">{$updateInfo.current || "—"}</b></span>
      <button class="btn" on:click={onCheckUpdate} disabled={checking}>{checking ? "检查中…" : "检查更新"}</button>
      <button class="btn" on:click={() => openURL($updateInfo.url || releasesPage)}>发布页 ↗</button>
    </div>

    {#if $updateInfo.hasUpdate}
      <div class="upd new">
        发现新版本 <b>{$updateInfo.latest}</b>
        {#if $updateInfo.publishedAt}<span class="dim">· 发布于 {localTime($updateInfo.publishedAt)}</span>{/if}
        <button class="btn btn-primary btn-xs" on:click={() => openURL($updateInfo.url || releasesPage)}>前往下载</button>
      </div>
      {#if $updateInfo.notes}<pre class="notes">{$updateInfo.notes}</pre>{/if}
    {:else if $updateInfo.error}
      <div class="upd bad">检查更新失败：{$updateInfo.error}</div>
    {:else if $updateInfo.checkedAt}
      <div class="upd ok">已是最新版本<span class="dim"> · 检查于 {localTime($updateInfo.checkedAt)}</span></div>
    {/if}

    <label class="cline" title="启动时向 GitHub 查询一次最新发布版本；不会上传任何配置信息">
      <input type="checkbox" checked={!config.disableUpdateCheck}
             on:change={(e) => (config.disableUpdateCheck = !e.currentTarget.checked)} />
      <span>启动时自动检查新版本（向 GitHub 发起一次请求）</span>
    </label>
  </section>

  <section class="about">
    <div class="ahead"><h3>测速与出口 IP</h3></div>
    <p class="hint" style="margin-top:0">测速与「出口 IP」通过所选线路访问下列目标。默认目标已内置国内可达的延迟/取 IP 端点，下载测速默认用 Cloudflare（出口在海外时可用）。<b>若线路出口在国内</b>、默认目标访问不了，可在此指定国内可达的地址（留空即用内置默认，多目标按序回退）。</p>
    <label class="field"><span class="lbl">下载测速地址（大文件，探测只取前 ~20MB）</span>
      <input class="mono" bind:value={config.speedTestURL} placeholder="留空 = 默认（Cloudflare）；国内出口可填域内大文件直链" spellcheck="false" autocomplete="off" /></label>
    <label class="field"><span class="lbl">出口 IP 查询地址（返回纯文本 IP）</span>
      <input class="mono" bind:value={config.ipCheckURL} placeholder="留空 = 默认（chinadong.net / 4.ipw.cn / ipify）" spellcheck="false" autocomplete="off" /></label>
  </section>

  <div class="foot">
    {#if platform.vaultSupported}
      <label class="cline enc" title="开启后，账户与线路的密码/私钥写入 Windows 凭据管理器，config.json 仅保留占位符">
        <input type="checkbox" bind:checked={config.encryptCredentials} />
        <span>凭据加密存储（Windows 凭据管理器）</span>
      </label>
    {/if}
    <p class="hint">修改后请点顶栏「保存」生效。导出的配置文件含明文凭据，请妥善保管。</p>
  </div>
</div>

<style>
  .settings { display: flex; flex-direction: column; gap: 16px; max-width: 720px; }
  .shead h2 { font-size: 18px; font-weight: 700; margin: 0 0 4px; }
  .seclabel { margin-bottom: -6px; }
  .seclabel h3 { font-size: 14px; font-weight: 700; margin: 0 0 3px; }
  .sub { font-size: 12.5px; color: var(--muted); margin: 0; line-height: 1.5; }

  .cols { display: flex; gap: 16px; align-items: flex-start; }
  .clist { width: 220px; flex: none; display: flex; flex-direction: column; gap: 4px; }
  .citem { display: flex; align-items: center; gap: 8px; text-align: left; background: var(--card); border: 1px solid var(--border); border-radius: 10px; padding: 9px 11px; cursor: pointer; color: var(--text); }
  .citem:hover { background: var(--card-2); }
  .citem.sel { border-color: var(--accent); background: var(--accent-soft); }
  .ci-main { display: flex; flex-direction: column; gap: 2px; min-width: 0; flex: 1; }
  .ci-name { font-size: 13px; font-weight: 600; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .ci-meta { font-size: 10.5px; color: var(--faint); }
  .def { font-size: 10px; color: var(--accent); border: 1px solid var(--accent); border-radius: 6px; padding: 1px 5px; flex: none; }
  .add { background: transparent; border: 1px dashed var(--border-strong); color: var(--muted); border-radius: 10px; padding: 9px; font-size: 12.5px; font-weight: 600; cursor: pointer; margin-top: 4px; }
  .add:hover { border-color: var(--accent); color: var(--accent); }

  .cdetail { flex: 1; min-width: 0; background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 16px 18px; }
  .frow { display: flex; align-items: center; gap: 10px; margin-bottom: 12px; }
  .acct-name { font-size: 15px; font-weight: 700; padding: 6px 9px; }
  .grow { flex: 1; }
  .iconbtn { color: var(--muted); padding: 7px 10px; }
  .field { display: flex; flex-direction: column; gap: 6px; font-size: 12px; color: var(--muted); }
  .field + .field { margin-top: 12px; }
  .lbl { font-size: 11.5px; color: var(--muted); }
  input, textarea { padding: 8px 10px; font-size: 13px; }
  textarea { font-size: 12px; resize: vertical; }
  .cline { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-top: 14px; cursor: pointer; }
  .cline .lbl { font-size: 12px; }
  .cline input { width: auto; }
  .note { font-size: 11.5px; color: var(--amber); background: var(--amber-soft); border: 1px solid rgba(251,191,36,0.3); border-radius: 8px; padding: 7px 10px; margin-bottom: 12px; }
  .empty { display: flex; flex-direction: column; align-items: flex-start; gap: 12px; color: var(--muted); font-size: 13px; padding: 12px 0; }

  .about { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 14px 16px; }
  .ahead h3 { font-size: 14px; font-weight: 700; margin: 0 0 10px; }
  .arow { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; }
  .cur { font-size: 12.5px; color: var(--muted); margin-right: 4px; }
  .cur b { color: var(--text); }
  .upd { font-size: 12.5px; margin-top: 10px; display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
  .upd.new { color: var(--accent); }
  .upd.ok { color: var(--green); }
  .upd.bad { color: var(--red); }
  .dim { color: var(--faint); font-weight: 400; }
  .notes { margin: 8px 0 0; padding: 10px 12px; background: var(--input); border: 1px solid var(--border); border-radius: 8px; font-size: 11.5px; line-height: 1.55; color: var(--muted); max-height: 220px; overflow: auto; white-space: pre-wrap; word-break: break-word; }
  .about .cline { margin-top: 12px; justify-content: flex-start; gap: 8px; }
  .about .cline span { font-size: 12.5px; color: var(--text); }

  .foot { border-top: 1px solid var(--border); padding-top: 12px; display: flex; flex-direction: column; gap: 6px; }
  .enc { max-width: 420px; }
  .enc span { font-size: 12.5px; color: var(--text); }
  .hint { font-size: 11.5px; color: var(--faint); margin: 0; }
</style>
