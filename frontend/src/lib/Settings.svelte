<script lang="ts">
  import type { Config, Credential, PlatformInfo } from "./types";

  export let config: Config;
  export let platform: PlatformInfo;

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
    <h2>认证账户</h2>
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

  .foot { border-top: 1px solid var(--border); padding-top: 12px; display: flex; flex-direction: column; gap: 6px; }
  .enc { max-width: 420px; }
  .enc span { font-size: 12.5px; color: var(--text); }
  .hint { font-size: 11.5px; color: var(--faint); margin: 0; }
</style>
