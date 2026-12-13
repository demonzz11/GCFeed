import { useState, useEffect, useRef } from "react";
import Markdown from "react-markdown";
import hljs from "highlight.js/lib/core";
import go from "highlight.js/lib/languages/go";
import js from "highlight.js/lib/languages/javascript";
import python from "highlight.js/lib/languages/python";
import sql from "highlight.js/lib/languages/sql";
import bash from "highlight.js/lib/languages/bash";
import "highlight.js/styles/github-dark.css";
import { ArrowUp, ArrowUpRight, BookOpen, CirclePlay, History, MessageSquare, Plus, RefreshCw, Search, Square, Trash2, X, Zap } from "lucide-react";
import "./assistant.css";

Object.entries({ go, javascript:js, python, sql, bash }).forEach(([name, grammar]) => hljs.registerLanguage(name, grammar));

const base = "/api/assistant";
const components = {
  a: ({ children }) => <span>{children}</span>,
  img: () => null,
  code: ({ className, children }) => {
    const language = className?.match(/language-([\w-]+)/)?.[1];
    if (!language || !hljs.getLanguage(language)) return <code>{children}</code>;
    // Only highlighter-generated, escaped code is rendered as HTML.
    const html = hljs.highlight(String(children), { language }).value;
    return <code className="hljs" dangerouslySetInnerHTML={{ __html:html }} />;
  }
};

async function stream(token, input, signal, onEvent) {
  const res = await fetch(base + "/chat", {
    method: "POST", signal, body: JSON.stringify(input),
    headers: { "Content-Type":"application/json", Accept:"text/event-stream", Authorization:"Bearer " + token }
  });
  if (!res.ok) {
    const body = await res.json().catch(() => ({}));
    throw Error(res.status === 401 ? "登录已失效，请重新登录" : body.error || "暂时无法生成回答");
  }
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
  let buffer = "";
  try {
    while (true) {
      const {value, done} = await reader.read();
      if (done) throw Error("连接中断，请重试");
      buffer += value;
      const frames = buffer.split(/\r?\n\r?\n/);
      buffer = frames.pop();
      for (const frame of frames) {
        const event = frame.match(/^event: (.+)$/m)?.[1];
        if (!event) continue;
        const data = JSON.parse(frame.match(/^data: (.+)$/m)[1]);
        if (event === "error") throw Error(data);
        if (event === "done") return data;
        onEvent(event,data);
      }
    }
  } finally { await reader.cancel().catch(() => {}); }
}

function Spark() {
  return <svg viewBox="0 0 64 64" aria-hidden="true" className="ai-spark">
    <defs><linearGradient id="ai-luster" x1="0" y1="0" x2="1" y2="1">
      <stop stopColor="#79fff2"/><stop offset=".5" stopColor="#66baff"/><stop offset="1" stopColor="#9f80ff"/>
    </linearGradient></defs>
    <path fill="url(#ai-luster)" d="M29 4C32 22 36 27 55 32 36 36 32 42 29 60 24 42 20 37 3 32 20 28 24 22 29 4Z"/>
    <path fill="#97f4ff" d="M51 1Q52 11 62 12Q52 14 51 23Q49 14 40 12Q49 11 51 1"/>
  </svg>;
}

function Reply({turn, onNavigate}) {
  return <article className="ai-turn">
    <div className="ai-question">{turn.question}</div>
    <div className="ai-reply"><div className="ai-by"><Spark/> GCFeed 助手</div>
      <Markdown components={components}>{turn.answer}</Markdown>
      {turn.cards?.length > 0 && <>
        <div className="ai-sources">站内视频 · 依据标题和描述</div>
        <div className="ai-cards">{turn.cards.map((card, i) => (
          <button key={card.video_id} onClick={() => onNavigate("/videos/" + card.video_id)}>
            <div>{card.cover_url && <img alt="" src={card.cover_url} onError={e => e.target.hidden=true}/>}<CirclePlay size={22}/></div>
            <span><strong>{i+1}. {card.title}</strong><small>{card.author} · ID {card.video_id}</small></span>
            <ArrowUpRight size={17}/>
          </button>
        ))}</div>
      </>}
    </div>
  </article>;
}

const suggestions = [
  [Search, "找视频", "帮我找几条讲 Redis 缓存的视频"],
  [BookOpen, "学知识", "想学 Go 并发，可以从哪些站内视频开始？"],
  [Zap, "解疑惑", "缓存穿透和缓存雪崩有什么区别？"]
];
const aboutVideo = [
  [BookOpen, "快速总结", "根据标题和描述，总结这条视频的主题"],
  [Zap, "解释概念", "这条视频涉及哪些关键概念？"],
  [Search, "延伸学习", "还有哪些相关的站内视频？"]
];

export default function Assistant({route,token,request,onNavigate}) {
  const params = new URLSearchParams(route.split("?")[1] || "");
  const id = params.get("thread") || "";
  const videoID = Number(params.get("video")) || 0;
  const [thread,setThread] = useState(null);
  const [recent,setRecent] = useState([]);
  const [open,setOpen] = useState(false);
  const [available,setAvailable] = useState(null);
  const [video,setVideo] = useState(null);
  const [draft,setDraft] = useState("");
  const [pending,setPending] = useState(null);
  const [status,setStatus] = useState("");
  const [error,setError] = useState("");
  const active = useRef(null);
  const area = useRef(null);
  const list = useRef(null);
  const stick = useRef(true);
  const turns = thread?.turns || [];
  const busy = !!pending;
  const scoped = thread?.video_id || videoID;

  useEffect(() => {
    const c = new AbortController();
    const opt = { token, signal:c.signal };
    async function start() {
      const result = await request(base+"/threads", opt);
      if (c.signal.aborted) return;
      setAvailable(result.available);
      setRecent(result.threads);
      const t = id && await request(base+"/threads/"+encodeURIComponent(id), opt);
      if (c.signal.aborted) return;
      if (t) setThread(t);
      const v = t?.video_id || videoID;
      if (v) setVideo(await request("/api/videos/"+v, opt));
    }
    if (token) start().catch(e => { if (!c.signal.aborted) setError(e.status===401 ? "登录已过期，请重新登录" : e.message); });
    return () => { c.abort(); active.current?.abort(); };
  }, [id,videoID,request,token]);

  useEffect(() => {
    if (stick.current && list.current) list.current.scrollTop=list.current.scrollHeight;
  },[pending,thread,status]);
  useEffect(() => {
    area.current.style.height="auto";
    area.current.style.height=Math.min(132,area.current.scrollHeight)+"px";
  },[draft]);

  const blocked = !!token && (!available || (id && !thread) || (scoped && !video));
  async function send(regenerate=false) {
    if (!token) return onNavigate("/auth");
    const question=regenerate ? turns.at(-1)?.question : draft.trim();
    if (!question || active.current || blocked) return;
    const c = new AbortController();
    active.current=c;
    stick.current=true;
    setError(""); setStatus("正在连接");
    setPending({question,answer:"",regenerate});
    if (!regenerate) setDraft("");
    try {
      const result=await stream(token, {thread_id:id, revision:thread?.revision || 0, video_id:scoped, question, regenerate}, c.signal, (kind,data) => {
        if (c.signal.aborted) return;
        if (kind==="status") setStatus(data);
        if (kind==="reset" || kind==="delta") {
          setPending(old => old && ({...old,answer:kind==="reset" ? "" : old.answer+data}));
        }
      });
      if (c.signal.aborted) return;
      if (!id) onNavigate("/assistant?thread="+result.id);
      else {
        setThread(result);
        setRecent(old=>[result,...old.filter(t=>t.id!==id)]);
      }
    } catch(e) {
      if (!regenerate) setDraft(question);
      setError(c.signal.aborted ? "已停止生成" : e.message);
    } finally {
      active.current=null;
      setPending(null);
    }
  }
  async function clear() {
    if (busy || !id || !window.confirm("清空这段对话及其历史记录？")) return;
    try {
      await request(base+"/threads/"+encodeURIComponent(id), {method:"DELETE",token});
      onNavigate("/assistant");
    } catch(e) {setError(e.message);}
  }
  const empty=!turns.length && !busy;
  return <main className="ai-page">
    <header className="ai-head">
      <div><Spark/> AI 助手 <small>DeepSeek</small></div>
      <nav>
        <button onClick={() => {setOpen(false);setDraft("");setError("");onNavigate("/assistant");}} disabled={busy} title="新对话"><Plus/>新对话</button>
        <button onClick={()=>setOpen(!open)} disabled={!token || busy} title="历史记录"><History/>历史记录</button>
        {id && <button onClick={clear} disabled={busy} aria-label="清空对话" title="清空对话"><Trash2/></button>}
      </nav>
    </header>
    {open && <aside className="ai-history">
      <div>最近对话<button aria-label="关闭历史" onClick={()=>setOpen(false)}><X/></button></div>
      {!recent.length && <p>还没有保存的对话</p>}
      {recent.map(t=><button key={t.id} onClick={()=>{setOpen(false);onNavigate("/assistant?thread="+t.id);}}>
        <MessageSquare/><span>{t.title}</span></button>)}
    </aside>}
    <div className="ai-scroll" ref={list} onScroll={e=>{
      const el=e.currentTarget;
      stick.current=el.scrollHeight-el.scrollTop-el.clientHeight<90;
    }}>
      <div className="ai-inner">
        {empty && <section className="ai-intro">
          <Spark/><h1>{scoped ? "关于这条视频，想了解什么？" : "今天想探索什么？"}</h1>
          <p>{scoped ? "我可以根据视频的标题和描述回答问题。" : "找站内视频，梳理知识，或者聊聊你的问题。"}</p>
          <div className="ai-prompts">{(scoped ? aboutVideo : suggestions).map(([Icon,label,q])=>
            <button key={label} onClick={()=>{setDraft(q);area.current.focus();}}>
              <span><Icon size={18}/>{label}<ArrowUpRight size={15}/></span>{q}
            </button>)}</div>
        </section>}
        {(pending?.regenerate ? turns.slice(0,-1) : turns).map((turn,i)=><Reply key={i} turn={turn} onNavigate={onNavigate}/>)}
        {pending && <><Reply turn={pending} onNavigate={onNavigate}/><span role="status" className="ai-progress">{pending.answer?"正在生成":status} …</span></>}
        {!busy && !!turns.length && <button className="ai-regen" disabled={blocked} onClick={()=>send(true)}><RefreshCw size={14}/>重新生成</button>}
      </div>
    </div>
    <div className="ai-bottom ai-inner">
      {video && <button className="ai-context" onClick={()=>onNavigate("/videos/"+scoped)}><CirclePlay size={16}/>{video.title} · 仅标题与描述</button>}
      {error && <div role="alert">{error}</div>}
      {available===false && <div role="status">AI 服务尚未配置，仍可查看历史记录或使用顶部搜索。</div>}
      <div className="ai-compose">
        <textarea aria-label="向助手提问" ref={area} rows={1} maxLength={1200} placeholder={token?"输入问题，或描述想找的视频…":"登录后即可开始对话"} value={draft} readOnly={busy} onChange={e=>setDraft(e.target.value)}
          onKeyDown={e=>{if(e.key==="Enter"&&!e.shiftKey&&!e.nativeEvent.isComposing){e.preventDefault();send();}}}/>
        <div><span><Spark/>DeepSeek</span>
          {busy ? <button aria-label="停止生成" onClick={()=>active.current?.abort()}><Square fill="currentColor" size={16}/></button>
            : <button aria-label={token?"发送":"登录"} disabled={!!token && (!draft.trim() || !!blocked)} onClick={()=>send()}>{token?<ArrowUp/>:"登录"}</button>}
        </div>
      </div>
      <footer>回答由 AI 生成，请核实重要信息。提问和相关资料将发送至 DeepSeek。</footer>
    </div>
  </main>;
}
