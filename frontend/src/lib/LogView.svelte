<script lang="ts">
  import { afterUpdate } from "svelte";
  import { logs } from "./stores";
  import { clearLogs } from "./api";

  // Clear the backend ring too: it retains destination hosts from proxy
  // activity, so emptying only this view would leave that data in memory.
  async function onClear() {
    logs.set([]);
    try { await clearLogs(); } catch (_) { /* view is cleared regardless */ }
  }

  let box: HTMLDivElement;
  let stick = true;

  function onScroll() {
    if (!box) return;
    stick = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
  }

  afterUpdate(() => {
    if (stick && box) box.scrollTop = box.scrollHeight;
  });

  function time(iso: string): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    const p = (x: number) => String(x).padStart(2, "0");
    return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
  }
</script>

<section class="card">
  <div class="head">
    <h2>日志</h2>
    <button class="btn btn-xs" on:click={onClear}>清空</button>
  </div>
  <div class="log" bind:this={box} on:scroll={onScroll}>
    {#each $logs as e}
      <div class="line" data-level={e.level}>
        <span class="t mono">{time(e.time)}</span>
        <span class="lvl" data-level={e.level}>{e.level}</span>
        <span class="msg">{e.msg}</span>
      </div>
    {/each}
    {#if $logs.length === 0}
      <div class="empty">暂无日志</div>
    {/if}
  </div>
</section>

<style>
  .card {
    background: var(--card);
    border: 1px solid var(--border);
    border-radius: var(--radius);
    padding: 14px 16px;
    box-shadow: var(--shadow);
    margin-top: 4px;
  }
  .head { display: flex; align-items: center; justify-content: space-between; margin-bottom: 10px; }
  h2 { font-size: 13px; font-weight: 700; margin: 0; color: var(--text); text-transform: uppercase; letter-spacing: 0.03em; }
  .log {
    height: 210px; overflow-y: auto;
    font-family: var(--mono);
    font-size: 12px; line-height: 1.65;
    background: var(--input); border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 10px 12px;
  }
  .line { display: flex; gap: 10px; white-space: pre-wrap; word-break: break-all; }
  .t { color: var(--faint); flex-shrink: 0; }
  .lvl { flex-shrink: 0; width: 44px; text-transform: uppercase; font-size: 10px; padding-top: 1px; font-weight: 600; }
  .lvl[data-level="info"] { color: var(--accent); }
  .lvl[data-level="warn"] { color: var(--amber); }
  .lvl[data-level="error"] { color: var(--red); }
  .lvl[data-level="debug"] { color: var(--faint); }
  .msg { color: var(--text); }
  .empty { color: var(--faint); text-align: center; padding: 66px 0; font-size: 13px; }
</style>
