import { useEffect, useRef, useState } from "react";

export function SearchBox({ mode, query, onNavigate }) {
  function submit(event) {
    event.preventDefault();
    const q = event.currentTarget.elements.q.value.trim();
    if (q) onNavigate("/search?" + new URLSearchParams({ q, mode }));
  }
  return (
    <form className="search-box" role="search" onSubmit={submit}>
      <input key={query} defaultValue={query} name="q" type="search" maxLength={64}
        aria-label="搜索视频" placeholder="搜索视频" required />
      <button type="submit" aria-label="搜索">
        <span className="material-symbols-outlined">search</span>
      </button>
    </form>
  );
}

const modes = { keyword: "关键词", semantic: "语义搜索", hybrid: "混合搜索", mock: "Mock 检索" };
const fallbackMessage = {
  keyword_timeout: "关键词检索超时",
  keyword_error: "关键词检索暂不可用",
  keyword_unsupported: "当前输入不支持关键词匹配",
  semantic_timeout: "语义检索超时",
  disabled: "语义服务未启用",
  capacity: "索引超过容量限制",
  not_ready: "语义索引尚未就绪",
  budget: "调用预算不足或已暂停",
  rate_limit: "语义服务请求过多"
};

export function SearchPage({ mode, query, token, request, VideoGrid, onNavigate }) {
  const [items, setItems] = useState([]);
  const [page, setPage] = useState({});
  const [loading, setLoading] = useState(Boolean(query));
  const [error, setError] = useState("");
  const active = useRef(null);

  async function load(cursor = "") {
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    const { signal } = controller;
    setLoading(true);
    setError("");
    if (!cursor) {
      setItems([]);
      setPage({});
    }
    try {
      const params = new URLSearchParams({ q: query, mode, limit: "12" });
      if (cursor) params.set("cursor", cursor);
      const result = await request("/api/search/videos?" + params, { token, signal });
      if (signal.aborted) return;
      setPage(result);
      setItems(previous => cursor ? [...previous, ...result.items] : result.items);
    } catch (err) {
      if (!signal.aborted) setError(err.message || "搜索失败");
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  }

  // The parent keys this page by query and identity, including history changes.
  useEffect(() => {
    if (query) load();
    return () => active.current?.abort();
  }, []);

  return (
    <main className="profile-page search-page">
      <section className="profile-card">
        <header><h2>{query ? "“" + query + "” 的搜索结果" : "搜索视频"}</h2></header>
        <div className="search-modes" role="group" aria-label="检索模式">
          {["keyword", "semantic", "hybrid"].map(value => (
            <button key={value} type="button" className="ghost-button compact"
              aria-pressed={mode === value} disabled={mode === value}
              onClick={() => onNavigate("/search?" + new URLSearchParams({ q: query, mode: value }))}>
              {modes[value]}
            </button>
          ))}
        </div>
        {page.actual_mode === "hybrid" && <p role="status">关键词与语义混合 · {page.model_version}</p>}
        {page.actual_mode === "hybrid_mock" && <p role="status">关键词与 Mock 测试索引混合，排序不代表语义相关性</p>}
        {page.actual_mode === "mock" && <p role="status">Mock 测试索引，排序不代表语义相关性</p>}
        {page.actual_mode === "semantic" && <p role="status">当前语义索引 · {page.model_version}</p>}
        {page.fallback_reason && <p role="status">
          {fallbackMessage[page.fallback_reason] || "语义服务暂不可用"}，已切换到{page.actual_mode === "keyword" ? "关键词检索" : modes[page.actual_mode]}
        </p>}
        {items.length > 0 &&
          <VideoGrid state="ready" videos={items} onSelect={item => onNavigate("/videos/" + item.video_id)} />}
        <div role="status" className="search-status">
          {!query && "输入标题或描述中的关键词，多个关键词用空格分隔"}
          {loading && "正在搜索…"}
          {!loading && !error && query && !items.length && "没有找到相关视频，试试其他关键词"}
          {error && <>{error}<button className="ghost-button compact" onClick={() => load()}>重新搜索</button></>}
          {!loading && !error && page.has_more &&
            <button className="ghost-button" onClick={() => load(page.next_cursor)}>加载更多</button>}
          {page.paging_unavailable && "分页暂不可用，仅显示首屏结果"}
          {page.truncated && !page.paging_unavailable && "仅展示前 200 条，请缩小搜索范围"}
        </div>
      </section>
    </main>
  );
}

export function VideoPage({ id, request, WorkPlayer, onNavigate }) {
  const [video, setVideo] = useState(null);
  const [author, setAuthor] = useState("");
  const [message, setMessage] = useState("正在加载视频…");
  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    request("/api/videos/" + id, { signal })
      .then(item => {
        if (signal.aborted) return;
        setVideo(item);
        request("/api/users/" + item.author_id, { signal })
          .then(profile => { if (!signal.aborted) setAuthor(profile.nickname); })
          .catch(() => {}); // A missing profile must not block playback.
      })
      .catch(err => {
        if (!signal.aborted) setMessage(err.status === 404 ? "视频不存在或已下线" : "视频加载失败");
      });
    return () => controller.abort();
  }, [id, request]);

  return (
    <main className="profile-page search-page">
      {video ? (
        <article className="work-viewer">
          <header>
            <h2>{video.title}</h2>
            <button className="ghost-button compact" onClick={() => onNavigate("/users/" + video.author_id)}>
              {author || "作者主页"}
            </button>
            <button className="ask-video" onClick={() => onNavigate("/assistant?video=" + id)}>
              <span className="material-symbols-outlined">auto_awesome</span> 问 AI
            </button>
          </header>
          <WorkPlayer video={video} />
          <p>{video.description}</p>
        </article>
      ) : <p role="status">{message}</p>}
    </main>
  );
}
