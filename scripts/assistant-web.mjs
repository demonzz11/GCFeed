import puppeteer from "puppeteer-core";
import assert from "node:assert/strict";
import path from "node:path";

const root = process.argv[2];
const browser = await puppeteer.launch({ browser:"firefox", executablePath:process.env.FIREFOX_PATH, headless:true });
try {
  const page = await browser.newPage();
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  page.setDefaultTimeout(12000);
  await page.setViewport({width:1440,height:920});
  const shot = async name => {
    await page.evaluate(()=>document.fonts.ready);
    await new Promise(r=>setTimeout(r,300));
    await page.screenshot({path:path.join(process.env.GCFEED_SCREENSHOTS,name+".png")});
  };
  const visible = text=>page.waitForFunction(s=>document.body.innerText.includes(s),{},text);
  const ask = async text=>{
    await page.waitForSelector(".ai-compose textarea:not([readonly])");
    await page.focus(".ai-compose textarea");
    await page.keyboard.down("Control");await page.keyboard.press("a");await page.keyboard.up("Control");
    await page.keyboard.type(text);
    await page.waitForSelector(".ai-compose button:not(:disabled)");
    await page.keyboard.press("Enter");
  };
  await page.goto(root+"/assistant",{waitUntil:"domcontentloaded"});
  await page.evaluate(token=>{
    localStorage.setItem("gcfeed.accessToken",token);
    localStorage.setItem("gcfeed.user",JSON.stringify({id:701,nickname:"小林",avatar_url:"/uploads/avatar.svg"}));
  },process.env.TEST_TOKEN);
  await page.reload({waitUntil:"domcontentloaded"});
  await page.waitForSelector('.ai-head button[title="历史记录"]:not(:disabled)');
  await shot("home");
  await ask("帮我找几条讲 Redis 缓存的视频");
  await page.waitForSelector(".ai-cards");
  assert.equal((await page.$$(".ai-cards button")).length,3);
  await shot("results");
  await page.click(".ai-cards button");
  await page.waitForFunction(()=>location.pathname==="/videos/15" && document.querySelector("video")?.readyState>=2);
  await page.goBack();
  await page.waitForSelector(".ai-regen");
  await ask("给我一个 Go 示例");
  await page.waitForSelector(".ai-reply pre code.hljs span");
  await page.waitForSelector(".ai-regen");
  await shot("code");
  await page.click(".ai-regen");
  await page.waitForSelector(".ai-regen");
  await page.reload({waitUntil:"domcontentloaded"});
  await page.waitForSelector(".ai-reply pre code.hljs span");
  assert.equal((await page.$$(".ai-turn")).length,2);
  await ask("等待停止");
  await visible("这段回答尚未完成");
  await page.click('[aria-label="停止生成"]');
  await visible("已停止生成");
  await page.click('button[title="历史记录"]');
  await page.waitForSelector(".ai-history>button");
  await page.click(".ai-history>button");
  page.once("dialog",dialog=>dialog.accept());
  await page.click('[aria-label="清空对话"]');
  await page.waitForFunction(()=>!location.search);
  await page.goto(root+"/videos/1",{waitUntil:"domcontentloaded"});
  await page.waitForSelector(".ask-video");
  await page.click(".ask-video");
  await page.waitForSelector(".ai-context");
  await page.click(".ai-prompts button");
  await page.click('[aria-label="发送"]');
  await page.waitForSelector(".ai-cards");
  await visible("根据标题和描述");
  await page.setViewport({width:390,height:844,isMobile:true});
  await shot("mobile");
  assert.equal(await page.evaluate(()=>document.querySelector(".ai-page").scrollWidth<=innerWidth),true);
  await ask("限流");
  await visible("请求过于频繁");
  assert.deepEqual(errors,[]);
  console.log("PASS chat, cards, playback, follow-up, Markdown, regeneration, persistence, stop, history, clear, video QA, mobile, rate limit");
} finally {
  await browser.close();
}
