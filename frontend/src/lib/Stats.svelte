<script lang="ts">
  import { onDestroy } from "svelte";
  import type { Config, InstanceStatus, FlowRecord, FlowSummaryPage } from "./types";
  import { statuses } from "./stores";
  import { bytes, rate, uptime } from "./format";
  import { setDetailStats, getDetailStats, getDetailSummary, setDetailSummaryMax, clearDetailStats } from "./api";

  export let config: Config;

  const upstreamLabel: Record<string, string> = { ssh: "SSH", socks5: "SOCKS5", group: "线路组", direct: "直连", chain: "链式" };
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
  $: typeDist = ["ssh", "socks5", "group", "chain", "direct"]
    .map((t) => ({ t, n: config.instances.filter((i) => i.upstream.type === t).length }))
    .filter((d) => d.n > 0);
  $: maxType = typeDist.length ? Math.max(...typeDist.map((d) => d.n)) : 0;

  function pct(v: number, max: number): number { return max > 0 ? Math.round((v / max) * 100) : 0; }
  const badge: Record<string, string> = { running: "运行中", starting: "启动中", stopping: "停止中", error: "错误", stopped: "已停止" };

  // ---- 详情统计（逐连接明细，默认关闭）----
  // 打开后后端才开始记录；记录只存在内存环形缓冲（上限 1000 条，满则汰旧），
  // 不落盘，退出即清空。
  let detailOn = !!config.detailStats;
  // Keep the switch in step with the persisted config: importing/saving a config
  // while this view stays mounted must not leave the UI showing "off" while the
  // backend is recording. Only react to changes that did not originate here.
  $: syncDetail(!!config.detailStats);
  function syncDetail(persisted: boolean) {
    if (persisted === detailOn) return;
    detailOn = persisted;
    if (persisted) startPolling(); else stopPolling();
  }
  let detailErr = "";
  let records: FlowRecord[] = [];
  let summaryPage: FlowSummaryPage = { total: 0, matched: 0, rows: [] };
  let detailTimer: ReturnType<typeof setInterval> | undefined;
  let filter = "";

  const DETAIL_LIMIT = 300; // 界面最多渲染的条数
  const SUMMARY_LIMIT = 300; // 汇总每次轮询最多取回/渲染的行数（后端排序后截断）

  // 「明细」逐条展示（1000 条环缓冲）；「汇总」是后端独立维护的累计 map，
  // 按目标 host:port 聚合，不随环淘汰丢失，直到清空/退出。轮询只取当前视图的数据。
  let view: "detail" | "summary" = "detail";

  // 汇总的目标种类数上限（0 = 后端默认 10000，硬上限 500000）。达到上限后
  // 新目标并入「（其他）」一行，已累计的数据不会被挤掉。
  const SUMMARY_MAX_CEIL = 500000;
  async function onLimitChange(ev: Event) {
    const el = ev.currentTarget as HTMLInputElement;
    const n = Math.max(0, Math.min(SUMMARY_MAX_CEIL, Math.floor(Number(el.value) || 0)));
    // 先更新本地配置再等待持久化：若用户随即点顶部「保存」，全局保存会带上新值，
    // 而不是用旧快照把刚持久化的上限覆盖回去。失败时回滚。
    const prev = config.detailSummaryMax;
    config.detailSummaryMax = n || undefined;
    el.value = n ? String(n) : "";
    try {
      await setDetailSummaryMax(n);
      detailErr = "";
    } catch (e) {
      config.detailSummaryMax = prev;
      el.value = prev ? String(prev) : "";
      detailErr = String(e);
    }
  }

  async function refreshDetail() {
    try {
      if (view === "summary") summaryPage = await getDetailSummary(SUMMARY_LIMIT, sortKey, sortDesc, filter.trim());
      else records = await getDetailStats(DETAIL_LIMIT);
      detailErr = "";
    } catch (e) {
      detailErr = String(e);
    }
  }
  function switchView(v: "detail" | "summary") {
    if (view === v) return;
    view = v;
    refreshDetail();
  }
  function startPolling() {
    stopPolling();
    refreshDetail();
    detailTimer = setInterval(refreshDetail, 1000);
  }
  function stopPolling() {
    if (detailTimer) { clearInterval(detailTimer); detailTimer = undefined; }
  }
  async function toggleDetail(on: boolean) {
    detailOn = on;
    try {
      await setDetailStats(on);
      detailErr = "";
      config.detailStats = on;
      if (on) startPolling(); else stopPolling();
    } catch (e) {
      detailErr = String(e);
      detailOn = !on; // 后端未接受，回滚开关
    }
  }
  async function onClearDetail() {
    try {
      await clearDetailStats();
      records = [];
      summaryPage = { total: 0, matched: 0, rows: [] };
      await refreshDetail();
    } catch (e) { detailErr = String(e); }
  }
  if (detailOn) startPolling();
  onDestroy(stopPolling);

  $: shown = filter.trim()
    ? records.filter((r) => {
        const q = filter.trim().toLowerCase();
        return r.host.toLowerCase().includes(q) || (r.url ?? "").toLowerCase().includes(q)
          || r.line.toLowerCase().includes(q) || r.ip.includes(q) || r.client.toLowerCase().includes(q);
      })
    : records;

  // 汇总视图的排序：点表头切换列，再点同一列反转方向。默认总流量降序。
  // 排序/过滤/截断都在后端完成（含 host:port 决胜键，避免同值行随 map 迭代序
  // 每秒跳动）；点表头立即重查，过滤输入最迟由下一次 1s 轮询带上。
  type SumKey = "count" | "up" | "down" | "total" | "last";
  let sortKey: SumKey = "total";
  let sortDesc = true;
  function setSort(k: SumKey) {
    if (sortKey === k) sortDesc = !sortDesc;
    else { sortKey = k; sortDesc = true; }
    refreshDetail();
  }

  function dur(ms: number): string {
    if (ms < 1000) return `${ms} ms`;
    const s = ms / 1000;
    if (s < 60) return `${s.toFixed(1)} s`;
    const m = Math.floor(s / 60);
    return `${m}m ${Math.round(s % 60)}s`;
  }
  function hhmmss(iso: string): string {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? "—" : d.toLocaleTimeString();
  }
  // 长期累计可跨天：非当天的时间戳补上日期，否则「最近」可能看起来比「最早」还早。
  function dayTime(iso: string): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "—";
    const now = new Date();
    const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate();
    return sameDay ? d.toLocaleTimeString() : `${d.getMonth() + 1}/${d.getDate()} ${d.toLocaleTimeString()}`;
  }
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

  <!-- 详情统计（可开关） -->
  <section class="card">
    <div class="chead">
      <h3>详情统计</h3>
      <label class="sw">
        <input type="checkbox" checked={detailOn} on:change={(e) => toggleDetail(e.currentTarget.checked)} />
        <span>{detailOn ? "已开启" : "已关闭"}</span>
      </label>
    </div>

    <p class="note">
      开启后按连接记录<strong>客户端、目标地址、端口、IP、URL、上下行字节</strong>等明细。记录含访问的域名/URL，属敏感信息；
      仅保存在内存（上限 1000 条，满则汰旧），<strong>不写入磁盘</strong>，退出即清空。
      「汇总」视图按目标（域名:端口）<strong>长期累计</strong>——独立于明细环，不随 1000 条上限汰旧丢失；目标种类数可设上限（默认 10000，最高 50 万，内存占用远低于 500MB），超出后新目标并入「（其他）」一行。同样仅存内存，退出即清空。<br />
      注意：即使本开关关闭，<strong>日志面板仍会记录目标主机</strong>（用于排障）；完整 URL 的路径与查询参数只在开启本开关时才写入日志。
      需要清除请用日志面板的「清空」。
    </p>

    {#if detailErr}<div class="err">{detailErr}</div>{/if}

    {#if detailOn}
      <div class="dtools">
        <div class="seg">
          <button class:on={view === "detail"} on:click={() => switchView("detail")}>明细</button>
          <button class:on={view === "summary"} on:click={() => switchView("summary")}>汇总</button>
        </div>
        <input class="finput" placeholder={view === "summary" ? "过滤：域名 / 端口" : "过滤：域名 / URL / IP / 线路"} bind:value={filter} />
        {#if view === "summary"}
          <span class="hint">{summaryPage.matched} / {summaryPage.total} 个目标{#if summaryPage.matched > summaryPage.rows.length}<span> · 显示前 {summaryPage.rows.length}</span>{/if}</span>
          <label class="lim" title="累计的目标（域名:端口）种类数上限，超出后新目标并入「（其他）」。留空 = 默认 10000。">
            上限
            <input class="finput lim-in" type="number" min="0" max={SUMMARY_MAX_CEIL} placeholder="10000"
              value={config.detailSummaryMax || ""} on:change={onLimitChange} />
          </label>
        {:else}
          <span class="hint">{shown.length} / {records.length} 条</span>
        {/if}
        <button class="btn" on:click={onClearDetail}>清空</button>
      </div>

      {#if view === "summary"}
        {#if summaryPage.total === 0}
          <div class="empty-row">还没有记录。产生代理流量后这里会按目标（域名:端口）实时汇总。</div>
        {:else if summaryPage.matched === 0}
          <div class="empty-row">没有匹配「{filter}」的目标。</div>
        {:else}
          <div class="dwrap">
            <div class="stbl">
              <div class="str sth">
                <span>目标</span>
                <span>端口</span>
                <button class="sort" class:on={sortKey === "count"} on:click={() => setSort("count")}>次数 {sortKey === "count" ? (sortDesc ? "▾" : "▴") : ""}</button>
                <button class="sort" class:on={sortKey === "up"} on:click={() => setSort("up")}>↑ 上行 {sortKey === "up" ? (sortDesc ? "▾" : "▴") : ""}</button>
                <button class="sort" class:on={sortKey === "down"} on:click={() => setSort("down")}>↓ 下行 {sortKey === "down" ? (sortDesc ? "▾" : "▴") : ""}</button>
                <button class="sort" class:on={sortKey === "total"} on:click={() => setSort("total")}>总流量 {sortKey === "total" ? (sortDesc ? "▾" : "▴") : ""}</button>
                <button class="sort" class:on={sortKey === "last"} on:click={() => setSort("last")}>最近 {sortKey === "last" ? (sortDesc ? "▾" : "▴") : ""}</button>
              </div>
              {#each summaryPage.rows as s (s.overflow ? "overflow" : s.host + ":" + s.port)}
                <div class="str" class:active={s.active > 0}>
                  {#if s.overflow}
                    <span class="trunc dim2" title="目标种类数达到上限后，新目标并入此行">（其他 · 超出上限）</span>
                    <span class="mono dim2">—</span>
                  {:else}
                    <span class="mono trunc" title={s.host}>{s.host}</span>
                    <span class="mono">{s.port}</span>
                  {/if}
                  <span class="mono" title={`共 ${s.count} 次连接${s.active ? `，${s.active} 个进行中` : ""}${s.errors ? `，${s.errors} 次出错` : ""}`}>
                    {s.count}{#if s.active}<span class="slive"> ·{s.active}</span>{/if}{#if s.errors}<span class="serr"> ✕{s.errors}</span>{/if}
                  </span>
                  <span class="mono">{bytes(s.bytesUp)}</span>
                  <span class="mono">{bytes(s.bytesDown)}</span>
                  <span class="mono">{bytes(s.bytesUp + s.bytesDown)}</span>
                  <span class="mono dim2" title={`最早 ${dayTime(s.first)} · 最近 ${dayTime(s.last)}`}>{dayTime(s.last)}</span>
                </div>
              {/each}
            </div>
          </div>
        {/if}
      {:else if records.length === 0}
        <div class="empty-row">还没有记录。产生代理流量后这里会实时出现连接明细。</div>
      {:else if shown.length === 0}
        <div class="empty-row">没有匹配「{filter}」的记录。</div>
      {:else}
        <div class="dwrap">
          <div class="dtbl">
            <div class="dtr dth">
              <span>时间</span><span>线路</span><span>协议</span><span>客户端</span><span>目标</span><span>端口</span>
              <span>IP</span><span>URL</span><span>↑</span><span>↓</span><span>耗时</span>
            </div>
            {#each shown as r (r.id)}
              <div class="dtr" class:active={r.active}>
                <span class="mono dim2">{hhmmss(r.start)}</span>
                <span class="c-name">{r.line}</span>
                <span class="proto">{r.proto}</span>
                <span class="mono trunc" title={r.client}>{r.client}</span>
                <span class="mono trunc" title={r.host}>{r.host}</span>
                <span class="mono">{r.port}</span>
                <span class="mono trunc" title={r.ip || "本地不可知（由上游解析）"}>{r.ip || "—"}</span>
                <span class="mono trunc" title={r.url || (r.proto === "CONNECT" ? "CONNECT 隧道内容已加密" : "")}>
                  {r.url ? `${r.method ?? ""} ${r.url}`.trim() : "—"}{#if r.status}<span class="dim"> · {r.status}</span>{/if}
                </span>
                <span class="mono">{bytes(r.bytesUp)}</span>
                <span class="mono">{bytes(r.bytesDown)}</span>
                <span class="mono dim2">{r.active ? "进行中" : dur(r.durationMs)}</span>
              </div>
              {#if r.err}<div class="drow-err">✕ {r.err}</div>{/if}
            {/each}
          </div>
        </div>
      {/if}
    {/if}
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

  /* 详情统计 */
  .sw { display: inline-flex; align-items: center; gap: 7px; font-size: 12px; color: var(--muted); cursor: pointer; user-select: none; }
  .sw input { cursor: pointer; }
  .note { font-size: 11.5px; color: var(--muted); margin: 0 0 10px; line-height: 1.6; }
  .note strong { color: var(--text); font-weight: 600; }
  .err { font-size: 12px; color: var(--red, #d33); margin-bottom: 8px; }

  .dtools { display: flex; align-items: center; gap: 10px; margin-bottom: 10px; }
  .seg { display: inline-flex; border: 1px solid var(--border); border-radius: 7px; overflow: hidden; flex: none; }
  .seg button { font-size: 11.5px; padding: 5px 12px; border: none; background: var(--card); color: var(--muted); cursor: pointer; }
  .seg button + button { border-left: 1px solid var(--border); }
  .seg button.on { background: var(--input); color: var(--text); font-weight: 600; }
  .lim { display: inline-flex; align-items: center; gap: 5px; font-size: 11px; color: var(--faint); white-space: nowrap; }
  .lim-in { flex: none; width: 76px; padding: 4px 7px; }
  .finput { flex: 1; min-width: 0; font-size: 12px; padding: 5px 9px; border: 1px solid var(--border); border-radius: 7px; background: var(--input); color: var(--text); }
  .finput:focus { outline: none; border-color: var(--accent); }
  .btn { font-size: 11.5px; padding: 5px 11px; border: 1px solid var(--border); border-radius: 7px; background: var(--card); color: var(--text); cursor: pointer; }
  .btn:hover { border-color: var(--border-strong); }

  /* 明细列多，横向可滚动，避免撑破页面 */
  .dwrap { overflow-x: auto; }
  .dtbl { display: flex; flex-direction: column; font-size: 11.5px; min-width: 1040px; }
  .dtr { display: grid; grid-template-columns: 74px 88px 60px 118px 1.4fr 50px 108px 1.8fr 72px 72px 68px; gap: 8px; align-items: center; padding: 6px 0; border-top: 1px solid var(--border); }
  .dtr.dth { color: var(--faint); font-size: 10.5px; text-transform: uppercase; letter-spacing: 0.03em; border-top: none; }
  .dtr.active { background: color-mix(in srgb, var(--accent) 7%, transparent); }
  .proto { font-size: 10.5px; font-weight: 600; color: var(--muted); }
  .trunc { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .drow-err { font-size: 11px; color: var(--red, #d33); padding: 0 0 6px 82px; }

  /* 汇总表 */
  .stbl { display: flex; flex-direction: column; font-size: 11.5px; min-width: 680px; }
  .str { display: grid; grid-template-columns: minmax(150px, 1.8fr) 52px 100px 88px 88px 92px 112px; gap: 8px; align-items: center; padding: 6px 0; border-top: 1px solid var(--border); }
  .str.sth { color: var(--faint); font-size: 10.5px; text-transform: uppercase; letter-spacing: 0.03em; border-top: none; }
  .str.active { background: color-mix(in srgb, var(--accent) 7%, transparent); }
  .sort { font: inherit; letter-spacing: inherit; color: inherit; background: none; border: none; padding: 0; cursor: pointer; text-align: left; }
  .sort:hover { color: var(--text); }
  .sort.on { color: var(--text); font-weight: 700; }
  .slive { color: var(--accent); }
  .serr { color: var(--red, #d33); }
</style>
