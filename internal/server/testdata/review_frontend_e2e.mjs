// MiaoDi 前端缺陷真实浏览器回归脚本（由 review_e2e_test.go 调用，也可独立运行）。
// 参数: <baseURL> <edgePath> <userDataDir>
// 覆盖:
//   S1: undo 在 ignoreLength>0 时改错输入框前缀位置导致下一次退格多删电脑字符
//   S2: 尾部撤回时迟到的 synced 把已撤回文本重新塞回历史记录
//   S3: 自动分段 paraTimer 在清空翻篇 / 电脑介入 rebase 后仍触发往输入框和电脑塞换行
//   S4: 控制页 status.html 断网后点复制仍复制旧 IP，且恢复联网后能正常复制新地址
import { spawn, execFileSync } from 'node:child_process';
import fs from 'node:fs/promises';
import path from 'node:path';

const [baseURL, edgePath, workDir] = process.argv.slice(2);
const origin = new URL(baseURL).origin;
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

let edgeProc = null;
let ws = null;
let nextId = 1;
const pending = new Map();
const jsErrors = [];

async function send(method, params = {}) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
}

async function evalJS(expression) {
  const r = await send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
  if (r.exceptionDetails) {
    const desc = r.exceptionDetails.exception?.description || r.exceptionDetails.text;
    throw new Error('页面 JS 执行异常: ' + desc);
  }
  return r.result?.value;
}

async function waitFor(label, fn, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  let lastErr = null;
  while (Date.now() < deadline) {
    try {
      const v = await fn();
      if (v) return v;
    } catch (e) { lastErr = e; }
    await sleep(50);
  }
  throw new Error(`等待超时: ${label}` + (lastErr ? ` (最后错误: ${lastErr.message})` : ''));
}

async function srvState() {
  const r = await fetch(baseURL + '/__review/state');
  if (!r.ok) throw new Error('查询测试服务端状态失败: ' + r.status);
  return r.json();
}

async function navigateRoot() {
  await send('Storage.clearDataForOrigin', { origin, storageTypes: 'local_storage' });
  await send('Page.navigate', { url: baseURL + '/' });
  await waitFor('index.html 加载', () => evalJS('document.readyState === "complete" && !!document.getElementById("input")'));
}

async function navigateRootWithInit(initSource) {
  const { identifier } = await send('Page.addScriptToEvaluateOnNewDocument', { source: initSource });
  try {
    await send('Storage.clearDataForOrigin', { origin, storageTypes: 'local_storage' });
    await send('Page.navigate', { url: baseURL + '/' });
    await waitFor('index.html 加载', () => evalJS('document.readyState === "complete" && !!document.getElementById("input")'));
  } finally {
    await send('Page.removeScriptToEvaluateOnNewDocument', { identifier });
  }
}

async function waitPhoneConnected() {
  await waitFor('手机 WS 已连接且 baseline 已处理完', () =>
    evalJS('window.__baselineHandled === true && typeof ws !== "undefined" && ws && ws.readyState === WebSocket.OPEN && getComputedStyle(document.getElementById("authOverlay")).display === "none"'));
}

async function typeInto(text) {
  await evalJS(`(() => {
    const el = document.getElementById('input');
    el.value = ${JSON.stringify(text)};
    el.dispatchEvent(new Event('input', { bubbles: true }));
    return el.value;
  })()`);
}

async function clickUndoRow(itemText) {
  return evalJS(`(() => {
    const panel = document.getElementById('historyPanel');
    if (!panel.classList.contains('open')) document.getElementById('historyBtn').click();
    const rows = [...document.querySelectorAll('#historyList .history-item')];
    const row = rows.find(r => r.querySelector('.history-text').textContent === ${JSON.stringify(itemText)});
    if (!row) throw new Error('历史列表里找不到行: ' + ${JSON.stringify(itemText)} + '，当前行=' + rows.map(r => r.querySelector('.history-text').textContent).join('|'));
    row.querySelector('.btn-mini.undo').click();
    return true;
  })()`);
}

async function pressBackspaceReal() {
  await evalJS(`(() => {
    const el = document.getElementById('input');
    el.focus();
    el.setSelectionRange(el.value.length, el.value.length);
    return true;
  })()`);
  const key = { key: 'Backspace', code: 'Backspace', windowsVirtualKeyCode: 8, nativeVirtualKeyCode: 8 };
  await send('Input.dispatchKeyEvent', { type: 'keyDown', ...key });
  await send('Input.dispatchKeyEvent', { type: 'keyUp', ...key });
}

const scenarios = [];

scenarios.push(['S1 undo 在 ignoreLength>0 时不篡改前缀/不误多退格', async () => {
  await fetch(baseURL + '/__review/reset', { method: 'POST' });
  await navigateRootWithInit(`localStorage.setItem('debounceDelay', '100');`);
  await waitPhoneConnected();

  await typeInto('旧段');
  await waitFor('旧段同步完成', async () => {
    const s = await srvState();
    const f = await evalJS('({ls: lastSentText, il: ignoreLength})');
    return s.baseline === '旧段' && s.pc === '旧段' && f.ls === '旧段' && f.il === 0;
  });

  // 模拟用户在电脑上点了一下鼠标（触发电脑介入 rebase，电脑字不变）
  await fetch(baseURL + '/__review/intervene', { method: 'POST' });
  await waitFor('手机收到 rebase', () => evalJS('ignoreLength === 2 && lastSentText === "" && document.getElementById("input").value === "旧段"'));

  await typeInto('旧段新句');
  await waitFor('新句同步完成', async () => {
    const s = await srvState();
    const f = await evalJS('({ls: lastSentText, il: ignoreLength})');
    return s.baseline === '新句' && s.pc === '旧段新句' && f.ls === '新句' && f.il === 2;
  });

  // 点击“旧段”的撤回：该段不在当前电脑基线里，服务端只应告知未找到、不改任何输入框/ignoreLength/基线
  await clickUndoRow('旧段');
  await waitFor('undoSentBusy 复位', () => evalJS('undoSentBusy === false'));
  await sleep(500); // 覆盖旧版固定 400ms 解锁窗口，确保观测的是稳定终态

  const before = await evalJS('({val: document.getElementById("input").value, il: ignoreLength, ls: lastSentText})');
  const srvBefore = await srvState();

  // 用户在手机上真实按 1 次 Backspace（删输入框末尾 1 个字）
  await pressBackspaceReal();
  await sleep(800);

  const after = await evalJS('({val: document.getElementById("input").value, il: ignoreLength, ls: lastSentText})');
  const srvAfter = await srvState();

  const inputRemoved = [...before.val].length - [...after.val].length;
  const pcRemoved = [...srvBefore.pc].length - [...srvAfter.pc].length;
  const effectiveAfter = after.val.substring(after.il);

  if (inputRemoved !== 1 || pcRemoved !== 1 || effectiveAfter !== srvAfter.baseline) {
    throw new Error(
      `按 1 次退格应只删电脑上 1 个已同步字且与手机有效区一致：\n` +
      `  点撤回前 input=${JSON.stringify(before.val)} ignoreLength=${before.il} lastSentText=${JSON.stringify(before.ls)}；撤回后未稳定快照 input=${JSON.stringify(before.val)}\n` +
      `  按退格前手机 input=${JSON.stringify(before.val)}，按退格后手机 input=${JSON.stringify(after.val)} (ignoreLength=${after.il}, lastSentText=${JSON.stringify(after.ls)})\n` +
      `  手机框删掉字数=${inputRemoved}，但电脑被退格字数=${pcRemoved}（退格前 PC=${JSON.stringify(srvBefore.pc)}，退格后 PC=${JSON.stringify(srvAfter.pc)}）\n` +
      `  手机有效区=${JSON.stringify(effectiveAfter)}，服务端基线=${JSON.stringify(srvAfter.baseline)}`
    );
  }
  return `手机删 1 字，电脑恰好退格 ${pcRemoved} 字；退格后 PC 有效尾段=${JSON.stringify(srvAfter.baseline)} 与手机一致`;
}]);

scenarios.push(['S2 尾部撤回不被迟到 synced 复活到历史', async () => {
  await fetch(baseURL + '/__review/reset', { method: 'POST' });
  const now = Date.now();
  const seed = JSON.stringify([
    { text: '第一段', ts: now - 60000 },
    { text: '第二段', ts: now - 60000 }, // 超过 15s 合并窗口，独立成行
  ]);
  await navigateRootWithInit(`localStorage.setItem('catdb_history', ${JSON.stringify(seed)}); localStorage.setItem('debounceDelay', '100');`);
  await waitPhoneConnected();

  // 打开历史面板确认“第二段”按钮行已渲染
  await evalJS(`(() => {
    const p = document.getElementById('historyPanel');
    if (!p.classList.contains('open')) document.getElementById('historyBtn').click();
    return true;
  })()`);

  // 让服务端 worker 在输入“第二段”时慢 350ms（模拟真实长粘贴/慢注入），
  // 使 undo 一定先于本次 diff 的 synced 回执执行。
  await fetch(baseURL + '/__review/slow?text=' + encodeURIComponent('第二段'), { method: 'POST' });
  await typeInto('第二段');
  await waitFor('worker 已进入慢速 TypeText(第二段)', async () => {
    const s = await srvState();
    return s.slowBusy === true && s.baseline === '第二段';
  });

  // 点击真实 DOM 撤回按钮
  await clickUndoRow('第二段');
  await waitFor('undoSentBusy 复位', () => evalJS('undoSentBusy === false'));
  await sleep(700); // 等慢 worker 完成 TypeText + 退格，所有在途回执全部落地

  const fin = await evalJS(`({
    val: document.getElementById('input').value,
    ls: lastSentText,
    hist: loadHistory().map(x => x.text)
  })`);
  const srv = await srvState();

  if (fin.val !== '' || fin.ls !== '' || srv.baseline !== '' || srv.pc !== '' || fin.hist.some(h => h.includes('第二段'))) {
    throw new Error(
      `尾部撤回已把电脑和输入框清空，但最终状态不一致：\n` +
      `  input=${JSON.stringify(fin.val)} lastSentText=${JSON.stringify(fin.ls)} 服务端基线=${JSON.stringify(srv.baseline)} 电脑模拟文本=${JSON.stringify(srv.pc)}\n` +
      `  历史列表=${JSON.stringify(fin.hist)}（已撤回的“第二段”不应再留在历史里）`
    );
  }
  return `撤回完成：PC、输入框、基线均为空，历史=${JSON.stringify(fin.hist)} 无复活项`;
}]);

scenarios.push(['S3 自动分段定时器在清空翻篇/电脑介入后不乱塞换行', async () => {
  await fetch(baseURL + '/__review/reset', { method: 'POST' });
  await navigateRootWithInit(`localStorage.setItem('debounceDelay', '100');`);
  await waitPhoneConnected();

  await evalJS(`(() => {
    const pg = document.getElementById('paraGap');
    pg.value = '1';
    pg.dispatchEvent(new Event('change', { bubbles: true }));
    const ap = document.getElementById('autopara');
    ap.checked = true;
    ap.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);

  // 子场景 3a：自动分段已排程 → 立刻点“清空翻篇” → 1.7s 后绝不能冒出换行
  await typeInto('自动分段测试句');
  await evalJS('sendTextDiff()'); // 立即发出并启动自动分段计时器
  await evalJS(`document.getElementById('clearBtn').click()`);
  await waitFor('清空后基线为空', async () => {
    const s = await srvState();
    return s.baseline === '';
  });
  await sleep(1700);
  const afterClear = await evalJS('({val: document.getElementById("input").value, ls: lastSentText, il: ignoreLength})');
  const srvClear = await srvState();

  // 子场景 3b：自动分段已排程 → 电脑端介入（rebase）→ 1.7s 后绝不能自动追加换行
  await fetch(baseURL + '/__review/reset', { method: 'POST' });
  await sleep(1200); // 让 3a 若有残留定时器先跑完再开始 3b，避免跨子场景混淆
  await evalJS(`(() => {
    const ap = document.getElementById('autopara');
    ap.checked = true;
    ap.dispatchEvent(new Event('change', { bubbles: true }));
    return true;
  })()`);
  await typeInto('另一句');
  await evalJS('sendTextDiff()');
  await fetch(baseURL + '/__review/intervene', { method: 'POST' });
  await waitFor('3b 手机收到 rebase', () => evalJS('lastSentText === "" && ignoreLength === document.getElementById("input").value.length && ignoreLength > 0'));
  await sleep(1600);
  const afterRebase = await evalJS('({val: document.getElementById("input").value, ls: lastSentText})');
  const srvRebase = await srvState();

  const problems = [];
  if (afterClear.val !== '' || srvClear.baseline !== '') {
    problems.push(`3a 点“清空翻篇”1.7s 后输入框=${JSON.stringify(afterClear.val)}、服务端基线=${JSON.stringify(srvClear.baseline)}（期望均为空，实际被旧 paraTimer 塞了换行并打到电脑）`);
  }
  if (srvRebase.baseline !== '' || afterRebase.ls !== '') {
    problems.push(`3b 电脑介入 rebase 1.6s 后服务端基线=${JSON.stringify(srvRebase.baseline)}、lastSentText=${JSON.stringify(afterRebase.ls)}（期望均为空，实际旧 paraTimer 追加换行触发新 diff）`);
  }
  if (problems.length) throw new Error(problems.join('\n'));
  return '清空翻篇与电脑介入后自动分段定时器均已取消，无幽灵换行';
}]);

scenarios.push(['S4 控制页断网不残留可复制旧 IP 且恢复联网正常', async () => {
  await send('Page.navigate', { url: baseURL + '/__page' });
  await waitFor('控制页加载并拿到在线地址', () =>
    evalJS('typeof lastAddr !== "undefined" && lastAddr.startsWith("http") && document.getElementById("addr").textContent.startsWith("http")'));

  await evalJS(`(() => {
    window.__copied = undefined;
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: (t) => { window.__copied = t; return Promise.resolve(); } }
    });
    const of = window.fetch.bind(window);
    window.__offline = true;
    window.fetch = (u, opts) => {
      if (window.__offline && String(u).startsWith('/__status')) {
        return Promise.resolve(new Response(JSON.stringify({ no_network: true, code: '1234', clients: 0 }), {
          status: 200, headers: { 'Content-Type': 'application/json' }
        }));
      }
      return of(u, opts);
    };
    return true;
  })()`);

  await evalJS('refresh()');
  await waitFor('界面显示断网文案', () => evalJS(`document.getElementById('addr').textContent === '未检测到局域网地址'`));
  await evalJS(`document.getElementById('copyBtn').click()`);
  await sleep(150);

  const offline = await evalJS(`({
    copied: window.__copied,
    lastAddr: lastAddr,
    ipTabsLen: document.getElementById('ipTabs').children.length,
    toast: document.getElementById('toast').textContent
  })`);
  if (offline.copied !== undefined || offline.lastAddr !== '' || offline.ipTabsLen !== 0) {
    throw new Error(`断网后点复制仍复制了断网前的旧地址：copied=${JSON.stringify(offline.copied)} lastAddr=${JSON.stringify(offline.lastAddr)} 残留IP标签数=${offline.ipTabsLen} toast=${JSON.stringify(offline.toast)}`);
  }

  // 恢复联网对称路径：必须能立即重新显示新地址并正常复制
  await evalJS('window.__offline = false; refresh()');
  await waitFor('恢复联网后重新显示地址', () => evalJS('lastAddr.startsWith("http")'));
  await evalJS(`document.getElementById('copyBtn').click()`);
  await waitFor('恢复联网后复制写入剪贴板', () => evalJS('typeof window.__copied === "string" && window.__copied.startsWith("http")'));
  return `断网时未复制旧地址（toast=${JSON.stringify(offline.toast)}），恢复联网后正常复制`;
}]);

async function freshHome() {
  await send('Page.navigate', { url: baseURL + '/' });
  await waitFor('首页连接并处理 baseline', () =>
    evalJS('window.__baselineHandled === true && typeof ws !== "undefined" && ws && ws.readyState === WebSocket.OPEN && document.getElementById("authOverlay").style.display === "none"'));
  await fetch(baseURL + '/__review/reset', { method: 'POST' });
  await evalJS(`(() => {
    saveHistory([]);
    renderHistory();
    const inp = document.getElementById('input');
    inp.value = '';
    const ap = document.getElementById('autopara');
    if (ap.checked) { ap.checked = false; ap.dispatchEvent(new Event('change', { bubbles: true })); }
  })()`);
}

scenarios.push(['S5 正向对照：正常停顿下自动分段功能仍可用', async () => {
  await freshHome();
  await evalJS(`(() => {
    const ap = document.getElementById('autopara');
    ap.checked = true;
    ap.dispatchEvent(new Event('change', { bubbles: true }));
    const gap = document.getElementById('paraGap');
    gap.value = '1';
    gap.dispatchEvent(new Event('input', { bubbles: true }));
  })()`);
  await typeInto('分段测试');
  await evalJS('sendTextDiff()');
  await sleep(1800);
  const f = await evalJS('({val: document.getElementById("input").value, ls: lastSentText})');
  const s = await srvState();
  if (f.ls !== '分段测试\n' || s.baseline !== '分段测试\n' || s.pc !== '分段测试\n') {
    throw new Error(`正常停顿 1.8s 后自动分段未生效：input=${JSON.stringify(f.val)} lastSent=${JSON.stringify(f.ls)} srvBase=${JSON.stringify(s.baseline)} pc=${JSON.stringify(s.pc)}`);
  }
  return '停顿后自动分段正常追加换行且与电脑/基线一致';
}]);

scenarios.push(['S6 对称路径：中间块撤回后手机删中间句且后续追加无幽灵退格', async () => {
  await freshHome();
  // 真实多同步块场景：先同步 '甲乙'，再同步 '丙丁'（历史存同步块，共两行）；预置时间戳避开 15s 合并窗
  await typeInto('甲乙');
  await evalJS('sendTextDiff()');
  await waitFor('首块同步', async () => (await srvState()).baseline === '甲乙');
  await typeInto('甲乙丙丁');
  await evalJS('sendTextDiff()');
  await waitFor('次块同步', async () => {
    const s = await srvState();
    return s.baseline === '甲乙丙丁' && s.pc === '甲乙丙丁';
  });
  await evalJS(`(() => {
    const now = Date.now();
    saveHistory([{ text: '甲乙', ts: now - 20000 }, { text: '丙丁', ts: now }]);
    renderHistory();
  })()`);

  await clickUndoRow('甲乙');
  await waitFor('中间块撤回回执完成', () => evalJS('undoSentBusy === false && lastSentText === "丙丁"'));
  await sleep(300);
  const afterUndo = await evalJS('({val: document.getElementById("input").value, ls: lastSentText, il: ignoreLength})');
  const s1 = await srvState();
  const hist = await evalJS('loadHistory().map(h => h.text)');
  if (afterUndo.val !== '丙丁' || afterUndo.ls !== '丙丁' || s1.baseline !== '丙丁' || s1.pc !== '甲乙丙丁' || hist.includes('甲乙')) {
    throw new Error(`中间块撤回状态不符：input=${JSON.stringify(afterUndo.val)} ls=${JSON.stringify(afterUndo.ls)} srvBase=${JSON.stringify(s1.baseline)} pc=${JSON.stringify(s1.pc)} hist=${JSON.stringify(hist)}`);
  }

  await typeInto('丙丁后');
  await evalJS('sendTextDiff()');
  await waitFor('后续追加收敛', async () => {
    const s = await srvState();
    const ls = await evalJS('lastSentText');
    return s.baseline === '丙丁后' && ls === '丙丁后';
  });
  const s2 = await srvState();
  const f2 = await evalJS('({val: document.getElementById("input").value, ls: lastSentText})');
  if (s2.pc !== '甲乙丙丁后' || f2.val !== '丙丁后' || f2.ls !== '丙丁后') {
    throw new Error(`中间撤回后追加“后”出现异常退格或错位：pc=${JSON.stringify(s2.pc)} 期望“甲乙丙丁后”（已撤回的“甲乙”留给用户手动删），手机=${JSON.stringify(f2)}`);
  }
  return '中间块只从手机有效区移除（电脑“甲乙”未误退格），撤回后基线对齐“丙丁”，再敲“后”电脑精准只增 1 字';
}]);

async function main() {
  await fs.rm(workDir, { recursive: true, force: true });
  await fs.mkdir(workDir, { recursive: true });
  edgeProc = spawn(edgePath, [
    '--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run', '--no-default-browser-check',
    '--disable-extensions', '--disable-background-networking', '--remote-debugging-port=0',
    '--window-size=430,932', `--user-data-dir=${workDir}`, 'about:blank',
  ], { stdio: ['ignore', 'pipe', 'pipe'] });
  edgeProc.stdout.resume();
  edgeProc.stderr.resume();

  const portFile = path.join(workDir, 'DevToolsActivePort');
  const portStr = await waitFor('Edge DevToolsActivePort', async () => {
    try { return (await fs.readFile(portFile, 'utf8')).trim().split('\n')[0]; } catch { return null; }
  }, 20000);

  const targets = await waitFor('CDP targets', async () => {
    try { const r = await fetch(`http://127.0.0.1:${portStr}/json/list`); return await r.json(); } catch { return null; }
  }, 15000);
  const page = targets.find(t => t.type === 'page');
  if (!page) throw new Error('未找到 page target');

  ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  ws.onmessage = (ev) => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) {
      const p = pending.get(m.id);
      pending.delete(m.id);
      if (m.error) p.reject(new Error(m.error.message)); else p.resolve(m.result || {});
    } else if (m.method === 'Runtime.exceptionThrown') {
      jsErrors.push(m.params.exceptionDetails?.exception?.description || m.params.exceptionDetails?.text || 'unknown');
    }
  };

  await send('Page.enable');
  await send('Runtime.enable');
  await send('Page.setDeviceMetricsOverride', { width: 390, height: 844, deviceScaleFactor: 2, mobile: true });
  // 观测用钩子（不修改业务）：WebSocket 收到 baseline 消息、等页面自己的 onmessage 同步处理完后再置标志位
  await send('Page.addScriptToEvaluateOnNewDocument', {
    source: `(() => {
      window.__baselineHandled = false;
      const OrigWS = window.WebSocket;
      window.WebSocket = class extends OrigWS {
        constructor(...args) {
          super(...args);
          this.addEventListener('message', (ev) => {
            try {
              if (JSON.parse(ev.data).type === 'baseline') {
                setTimeout(() => { window.__baselineHandled = true; }, 0);
              }
            } catch (_) {}
          });
        }
      };
    })();`,
  });

  const results = [];
  let failed = 0;
  for (const [name, fn] of scenarios) {
    jsErrors.length = 0;
    try {
      const detail = await fn();
      if (jsErrors.length) {
        throw new Error('执行期间页面抛出未捕获 JS 异常: ' + jsErrors.join(' ; '));
      }
      results.push({ name, pass: true, detail });
      console.log(`[PASS] ${name}: ${detail}`);
    } catch (e) {
      failed++;
      results.push({ name, pass: false, error: e.message });
      console.log(`[FAIL] ${name}:\n${e.message}`);
    }
  }

  console.log(`\nSUMMARY: ${results.filter(r => r.pass).length}/${results.length} passed`);
  if (failed > 0) process.exitCode = 1;
}

main().catch((e) => {
  console.error('E2E 运行器异常:', e);
  process.exitCode = 2;
}).finally(async () => {
  try { if (ws) ws.close(); } catch {}
  if (edgeProc && edgeProc.pid) {
    try { execFileSync('taskkill', ['/PID', String(edgeProc.pid), '/T', '/F'], { stdio: 'ignore' }); } catch {}
  }
  try { await fs.rm(workDir, { recursive: true, force: true }); } catch {}
});
