<script lang="ts">
  import { onDestroy } from "svelte";
  import type { Config, InstanceStatus } from "./types";
  import { statuses } from "./stores";
  import { bytes, rate, uptime } from "./format";

  export let config: Config;

  const upstreamLabel: Record<string, string> = { ssh: "SSH", socks5: "SOCKS5", group: "线路组", direct: "直连" };
  const nameById: Record<string, string> = {};
  $: for (const i of config.instances) nameById[i.id] = i.name || i.id;

  // Live status + per-line throughput, computed in the store subscription so
  // there is no reactive read/write loop on the rate accumulators.
  let live: InstanceStatus[] = [];
  let rates: Record<string, { up: number; down: number }> = {};
  let prev: Record<string, { up: number; down: number; t: number }> = {};
  const unsub = statuses.subscribe((list) => {
    const now = Date.now();
    const nextRates: Record<string, { up: number; down: number }> = {};
    const nextPrev: Record<string, { up: number; down: number; t: number }> = {};
    for (const s of list) {
      const p = prev[s.id];
      if (p && now > p.t) {
        const dt = (now - p.t) / 1000;
        nextRates[s.id] = {
          up: Math.max(0, (s.stats.bytesUp - p.up) / dt),
          down: Math.max(0, (s.stats.bytesDown - p.down) / dt),
        };
      }
      nextPrev[s.id] = { up: s.stats.bytesUp, down: s.stats.bytesDown, t: now };
    }
    prev = nextPrev;
    rates = nextRates;
    live = list;
  });
  onDestroy(unsub);

  // Aggregates.
  $: totalDown = live.reduce((a, s) => a + s.stats.bytesDown, 0);
  $: totalUp = live.reduce((a, s) => a + s.stats.bytesUp, 0);
  $: activeConns = live.reduce((a, s) => a + s.stats.activeConns, 0);
  $: totalConns = live.reduce((a, s) => a + s.stats.totalConns, 0);
  $: runningCount = live.filter((s) => s.state === "running").length;
  $: rateDown = Object.values(rates).reduce((a, r) => a + r.down, 0);
  $: rateUp = Object.values(rates).reduce((a, r) => a + r.up, 0);

  // Per-line traffic (total bytes), sorted desc, for the share bars.
  $: perLine = live
    .map((s) => ({ id: s.id, name: nameById[s.id] || s.id, total: s.stats.bytesDown + s.stats.bytesUp, down: s.stats.bytesDown, up: s.stats.bytesUp, state: s.state }))
    .filter((r) => r.total > 0)
    .sort((a, b) => b.total - a.total);
  $: maxLine = perLine.length ? perLine[0].total : 0;
  $: grandTotal = totalDown + totalUp;

  // Upstream-type distribution (from config).
  $: typeDist = ["ssh", "socks5", "group", "direct"]
    .map((t) => ({ t, n: config.instances.filter((i) => i.upstream.type === t).length }))
    .filter((d) => d.n > 0);
  $: maxType = typeDist.length ? Math.max(...typeDist.map((d) => d.n)) : 0;

  function pct(v: number, max: number): number { return max > 0 ? Math.round((v / max) * 100) : 0; }
  const badge: Record<string, string> = { running: "运行中", starting: "启动中", stopping: "停止中", error: "错误", stopped: "已停止" };
</script>

<div class="stats">
  <div class="shead"><h2>统计</h2><p class="sub">对运行中线路的流量、连接与吞吐做实时汇总。停止的线路计为 0。</p></div>

  <!-- 总量 KPI -->
  <div class="kpis">
    <div class="kpi"><span class="kv">{bytes(totalDown)}</span><span class="kl">↓ 累计下行</span><span class="krate">{rate(rateDown)}</span></div>
    <div class="kpi"><span class="kv">{bytes(totalUp)}</span><span class="kl">↑ 累计上行</span><span class="krate">{rate(rateUp)}</span></div>
    <div class="kpi"><span class="kv">{activeConns}<span class="kt"> / {totalConns}</span></span><span class="kl">活动 / 累计连接</span></div>
    <div class="kpi"><span class="kv">{runningCount}</span><span class="kl">运行中线路</span></div>
  </div>

  <!-- 各线路流量占比 -->
  <section class="card">
    <div class="chead"><h3>各线路流量</h3><span class="hint">按总流量（上行+下行）降序</span></div>
    {#if perLine.length === 0}
      <div class="empty-row">暂无流量数据。启动线路并产生流量后这里会实时统计。</div>
    {:else}
      <div class="bars">
        {#each perLine as r (r.id)}
          <div class="bar-row">
            <span class="bl">{r.name}</span>
            <div class="track"><div class="fill" style="width: {pct(r.total, maxLine)}%"></div></div>
            <span class="bv mono">{bytes(r.total)}<span class="dim"> · {grandTotal ? Math.round((r.total / grandTotal) * 100) : 0}%</span></span>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- 按上游类型 -->
  <section class="card">
    <div class="chead"><h3>上游类型分布</h3></div>
    {#if typeDist.length === 0}
      <div class="empty-row">还没有配置线路。</div>
    {:else}
      <div class="bars">
        {#each typeDist as d (d.t)}
          <div class="bar-row">
            <span class="bl">{upstreamLabel[d.t]}</span>
            <div class="track"><div class="fill neutral" style="width: {pct(d.n, maxType)}%"></div></div>
            <span class="bv mono">{d.n} 条</span>
          </div>
        {/each}
      </div>
    {/if}
  </section>

  <!-- 明细表 -->
  <section class="card">
    <div class="chead"><h3>线路明细</h3></div>
    <div class="tbl">
      <div class="tr th"><span>线路</span><span>状态</span><span>活动/累计</span><span>↑ 上行</span><span>↓ 下行</span><span>吞吐 ↓</span><span>时长</span></div>
      {#each live as s (s.id)}
        <div class="tr">
          <span class="c-name">{nameById[s.id] || s.id}</span>
          <span class="dim2">{badge[s.state] ?? s.state}</span>
          <span class="mono">{s.stats.activeConns}<span class="dim"> / {s.stats.totalConns}</span></span>
          <span class="mono">{bytes(s.stats.bytesUp)}</span>
          <span class="mono">{bytes(s.stats.bytesDown)}</span>
          <span class="mono">{rate(rates[s.id]?.down ?? 0)}</span>
          <span class="mono">{s.state === "running" ? uptime(s.stats.since) : "—"}</span>
        </div>
      {/each}
    </div>
  </section>
</div>

<style>
  .stats { display: flex; flex-direction: column; gap: 16px; max-width: 860px; }
  .shead h2 { font-size: 18px; font-weight: 700; margin: 0 0 4px; }
  .sub { font-size: 12.5px; color: var(--muted); margin: 0; }

  .kpis { display: grid; grid-template-columns: repeat(4, 1fr); gap: 12px; }
  .kpi { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 14px 16px; display: flex; flex-direction: column; gap: 4px; }
  .kv { font-size: 22px; font-weight: 700; color: var(--text); line-height: 1.1; }
  .kt { font-size: 14px; font-weight: 600; color: var(--faint); }
  .kl { font-size: 11.5px; color: var(--muted); }
  .krate { font-size: 11px; color: var(--green); font-family: var(--mono); }

  .card { background: var(--card); border: 1px solid var(--border); border-radius: var(--radius); box-shadow: var(--shadow); padding: 14px 16px; }
  .chead { display: flex; align-items: baseline; justify-content: space-between; gap: 12px; margin-bottom: 12px; }
  .chead h3 { font-size: 14px; font-weight: 700; margin: 0; }
  .hint { font-size: 11px; color: var(--faint); }
  .empty-row { font-size: 12.5px; color: var(--muted); padding: 6px 0; }

  .bars { display: flex; flex-direction: column; gap: 9px; }
  .bar-row { display: grid; grid-template-columns: 120px 1fr 130px; gap: 12px; align-items: center; }
  .bl { font-size: 12.5px; font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .track { height: 10px; background: var(--input); border-radius: 999px; overflow: hidden; }
  .fill { height: 100%; background: var(--accent); border-radius: 999px; min-width: 2px; transition: width 0.4s ease; }
  .fill.neutral { background: var(--border-strong); }
  .bv { font-size: 12px; text-align: right; }
  .dim { color: var(--faint); }

  .tbl { display: flex; flex-direction: column; font-size: 12px; }
  .tr { display: grid; grid-template-columns: 1.3fr 0.8fr 1fr 1fr 1fr 1fr 0.8fr; gap: 8px; align-items: center; padding: 7px 0; border-top: 1px solid var(--border); }
  .tr.th { color: var(--faint); font-size: 10.5px; text-transform: uppercase; letter-spacing: 0.03em; border-top: none; }
  .c-name { font-weight: 600; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .dim2 { color: var(--muted); }
</style>
