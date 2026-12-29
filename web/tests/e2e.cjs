/*
 * 端到端验收（Playwright，浏览器直接打真实后端 + 真实构建产物）
 *
 * 用法：
 *   1. 起一个用临时数据目录的服务（别指向自己的笔记目录）：
 *        cd server && go build -o /tmp/zfook .
 *        ZFOOK_ADDR=127.0.0.1:8080 ZFOOK_DATA=/tmp/zfook-e2e-data /tmp/zfook
 *   2. 在 web/ 下执行：
 *        CHROME_PATH=/path/to/chrome node tests/e2e.cjs
 *      （ZFOOK_BASE 默认 http://127.0.0.1:8080；CHROME_PATH 缺省用 playwright 自带解析）
 *
 *   ⚠️ 本脚本对数据目录是「有状态」的：同一个 ZFOOK_DATA 复用会假失败（回收站里残留上一轮的笔记、
 *   空目录已被拖入笔记、上一轮的草稿还在树里等）。**每次运行都必须用全新（空）的数据目录**，
 *   并且每跑一遍都重新起一个进程：rm -rf <data> && mkdir <data> && ZFOOK_DATA=<data> ./zfook
 *
 * 覆盖：启动无报错、10 按钮 × 选区三态、选区不丢、撤销、源码模式（按钮 / Ctrl+E 切换、纯文本编辑、行号对齐、
 * 隐藏工具条、落盘与回填）、保存三态与顶栏不跳、空稿不落盘、保存后 GET 文本 === 编辑器输出、
 * 粘贴图片上传、图片按钮选文件直接插入（单张 / 多选）、回收站删除/恢复/彻底删除、主题持久化、
 * 左侧目录 UI（搜索框 placeholder、收起/展开全部图标按钮、目录行 + 新建子目录、空目录无占位文字仍可拖入）、
 * 目录新建/移动、目录树拖拽排序（笔记重排、跨目录、目录跨父移动）、
 * 命令面板搜索、离开页面时落盘、导出菜单（Markdown / 后台生成 PDF 直接下载，不走 window.print）、
 * 选区失焦清除（点编辑器外部 / window blur / visibilitychange，工具栏与图片插入不回归）、
 * 保存按钮 A 方案（无框状态点，四态同宽、不跳工具条）、
 * 手机端 B 方案同版锁定（无工具条 / 无源码按钮、进入即锁定、点一行解锁定位光标、
 * 点「完成」或焦点离开重新锁定、桌面宽度行为不变、缩窄时自动退出源码模式）、
 * 标签功能已移除（无标签云 / 标签编辑 / 搜索面板标签分组，旧笔记 front matter 的 tags 仍原样保留，
 * 网络层不请求 /api/tags、/api/tree 不带 tag=、老 .ui.json 的 tag 字段不再被写回）、
 * 交互改版 5 项（[10e] 目录行点击=选中+开合 / caret 只开合；[18] 列表三件套分段紧凑、无下拉菜单；
 * [19] 树头刷新按钮旋转 + 重新拉取 + Toast；[17] 顶部导入固定 inbox、右键带入目录、上传完自动转后台；
 * [20] 按钮 data-phase 轨迹 / 进度环呼吸 / 小面板 / 前后端互斥 / 刷新恢复）。
 */
const fs = require('fs');
const { chromium } = require('playwright-core');

const BASE = process.env.ZFOOK_BASE || 'http://127.0.0.1:8080';
const EXE = process.env.CHROME_PATH || undefined;
const BASE_MD = '第一段文字\n\n第二段文字\n';
const PNG_1X1 =
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';

let passed = 0;
let failed = 0;
function check(name, cond, extra) {
  if (cond) {
    passed++;
    console.log('  PASS', name);
  } else {
    failed++;
    console.log('  FAIL', name, extra === undefined ? '' : JSON.stringify(extra));
  }
}

const apiGet = (page, url, id) =>
  page.evaluate(
    async ({ url, id }) => {
      const u = id ? url + (url.includes('?') ? '&' : '?') + 'id=' + encodeURIComponent(id) : url;
      const r = await fetch(u);
      return { status: r.status, body: await r.json() };
    },
    { url, id }
  );

async function uiPut(page, prefs) {
  await page.evaluate(
    (p) => fetch('/api/ui', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(p) }),
    prefs
  );
}

/**
 * 静默锁定（方案 A）：打开已有笔记默认 contenteditable=false。
 * 需要输入/选择文本之前，先像用户一样点一下正文解锁（不改变内容）。
 */
async function unlockEditor(page) {
  const locked = await page.evaluate(() => {
    const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    return !!el && el.getAttribute('contenteditable') === 'false';
  });
  if (!locked) return;
  const pos = await page.evaluate(() => {
    const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    const r = el.getBoundingClientRect();
    const x = Math.round(r.left + 12);
    const y = Math.round(Math.max(6, Math.min(window.innerHeight - 12, r.top + 14)));
    return { x, y };
  });
  await page.mouse.click(pos.x, pos.y);
  await waitUntil(
    async () =>
      await page.evaluate(() => {
        const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
        return !!el && el.getAttribute('contenteditable') === 'true' && document.activeElement === el;
      }),
    2500
  );
  await page.waitForTimeout(80);
}

async function selectOffsets(page, from, to) {
  await unlockEditor(page);
  return page.evaluate(
    ({ from, to }) => {
      const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      el.focus();
      const blocks = [...el.children].filter((c) => /^(P|H[1-6]|BLOCKQUOTE|UL|OL|PRE|DIV)$/.test(c.tagName));
      const total = blocks.map((b) => b.textContent).join('\n');
      if (from > total.length || to > total.length) return 'OUT_OF_RANGE ' + JSON.stringify(total);
      const locate = (off) => {
        let pos = 0;
        for (const b of blocks) {
          const walker = document.createTreeWalker(b, NodeFilter.SHOW_TEXT);
          let n;
          while ((n = walker.nextNode())) {
            const len = n.nodeValue.length;
            if (len > 0 && off >= pos && off <= pos + len) return [n, off - pos];
            pos += len;
          }
          if (off === pos) return [b, b.childNodes.length];
          pos += 1;
        }
        return null;
      };
      const a = locate(from);
      const z = locate(to);
      if (!a || !z) return 'LOCATE_FAIL';
      const r = document.createRange();
      r.setStart(a[0], a[1]);
      r.setEnd(z[0], z[1]);
      const s = getSelection();
      s.removeAllRanges();
      s.addRange(r);
      return 'ok';
    },
    { from, to }
  );
}

async function resetAndOpen(page, id, md) {
  await page.evaluate(
    async ({ id, md }) => {
      await fetch('/api/notes/' + id, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: md, tags: [] }),
      });
    },
    { id, md }
  );
  await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: id, dir: 'root/inbox', tag: null });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(450);
}

async function saveAndGet(page, id) {
  await page.keyboard.press('Control+s');
  await page.waitForTimeout(1600);
  return page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, id);
}

/**
 * 等源码模式切换完成。
 * 切源码态前会先落盘一次（PUT 在不给力的磁盘上可能花上半秒到一秒），固定 sleep 容易假失败，
 * 所以直接等 DOM 状态到位。
 */
async function waitSource(page, on) {
  await page.waitForFunction(
    (want) => {
      const pane = document.querySelector('#srcPane');
      const ed = document.querySelector('#edWrap');
      if (!pane || !ed) return false;
      return want ? !pane.hidden && ed.hidden : pane.hidden && !ed.hidden;
    },
    on,
    { timeout: 8000 }
  );
  await page.waitForTimeout(150);
}

/** 轮询等落盘结果到位（写盘慢时避免固定等待不够用） */
async function waitSaved(page, id, pred, ms = 5000) {
  const t0 = Date.now();
  let last = '';
  while (Date.now() - t0 < ms) {
    last = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, id);
    if (pred(last)) return last;
    await page.waitForTimeout(150);
  }
  return last;
}

/**
 * 轮询等某个条件成立（默认最多 3s，每 50ms 一次）。
 * 「改完服务端状态后断言目录树 / 编辑器 DOM」不能只靠固定 sleep：实测这台机器上
 * 「点删除 → 树里那一行消失」要 400~1400ms（服务端每个请求才 2ms，时间花在渲染与调度上），
 * 原来的 waitForTimeout(700/900) 偶发不够用就假失败。断言本身一个字都没放宽，
 * 只是把「等多久」交给条件判断。
 */
async function waitUntil(fn, timeout = 3000, interval = 50) {
  const t0 = Date.now();
  for (;;) {
    if (await fn()) return true;
    if (Date.now() - t0 > timeout) return false;
    await new Promise((r) => setTimeout(r, interval));
  }
}

/** 模拟一次 HTML5 拖放（pos: before / after / into），拖拽状态由组件里的 dragstart/dragover/drop 处理 */
async function synthDrag(page, fromSel, toSel, pos) {
  await page.evaluate(
    ({ fromSel, toSel, pos }) => {
      const from = document.querySelector(fromSel);
      const to = document.querySelector(toSel);
      if (!from || !to) throw new Error('missing drag element ' + fromSel + ' / ' + toSel);
      const dt = new DataTransfer();
      from.dispatchEvent(new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: dt }));
      const r = to.getBoundingClientRect();
      const y = pos === 'before' ? r.top + 3 : pos === 'after' ? r.bottom - 3 : r.top + r.height / 2;
      to.dispatchEvent(new DragEvent('dragover', { bubbles: true, cancelable: true, clientY: y, dataTransfer: dt }));
      to.dispatchEvent(new DragEvent('drop', { bubbles: true, cancelable: true, clientY: y, dataTransfer: dt }));
      from.dispatchEvent(new DragEvent('dragend', { bubbles: true, cancelable: true, dataTransfer: dt }));
    },
    { fromSel, toSel, pos }
  );
  await page.waitForTimeout(650);
}

async function toolbarCase(page, noteId, name, { from, to, action, again, type, undo, expect, headLevel = 2, tableSize = [2, 2] }) {
  await resetAndOpen(page, noteId, BASE_MD);
  const selRes = await selectOffsets(page, from === undefined ? 0 : from, to === undefined ? 0 : to);
  if (!selRes.startsWith('ok')) {
    check(name + ' (选区)', false, selRes);
    return;
  }
  if (action === 'head') {
    await page.click('.tb[data-md="head"]');
    await page.waitForTimeout(200);
    await page.click(`#headMenu .md-menu-item[data-level="${headLevel}"]`);
    await page.waitForTimeout(300);
  } else if (action === 'table') {
    await page.click('.tb[data-md="table"]');
    await page.waitForTimeout(200);
    await page.click(`#tableMenu .tcell[data-r="${tableSize[0]}"][data-c="${tableSize[1]}"]`);
    await page.waitForTimeout(300);
  } else if (action === 'ul' || action === 'ol' || action === 'task') {
    // 需求 1（方案 B 分段紧凑）：无序 / 有序 / 任务是三个平铺按钮，直接点，不再有二级菜单
    await page.click(`.tb[data-md="${action}"]`);
    await page.waitForTimeout(300);
  } else if (action) {
    await page.click(`.tb[data-md="${action}"]`);
    await page.waitForTimeout(300);
  }
  const selAction = await page.evaluate(() => getSelection().toString());
  if (again) {
    await page.click(`.tb[data-md="${action}"]`);
    await page.waitForTimeout(300);
  }
  if (type) {
    await page.keyboard.type(type);
    await page.waitForTimeout(300);
  }
  if (undo) {
    await page.keyboard.press('Control+z');
    await page.waitForTimeout(350);
  }
  const saved = await saveAndGet(page, noteId);
  check(name, saved === expect, { got: saved, want: expect, selAction });
  return { selAction, saved };
}

/** 把光标折叠放到指定顶层块的某段文本末尾（跳过 Vditor 标记 span） */
async function caretInBlock(page, blockIndex, text) {
  await unlockEditor(page);
  return page.evaluate(
    ({ blockIndex, text }) => {
      const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      el.focus();
      const blocks = [...el.children].filter((c) =>
        /^(P|H[1-6]|BLOCKQUOTE|UL|OL|PRE|DIV|TABLE)$/.test(c.tagName)
      );
      const b = blocks[blockIndex];
      if (!b) return 'NO_BLOCK';
      const inner = [...b.querySelectorAll('li, p, td, th')].find((x) => x.textContent.includes(text)) || b;
      const walker = document.createTreeWalker(inner, NodeFilter.SHOW_TEXT, {
        acceptNode(n) {
          if (n.parentElement && n.parentElement.closest('.vditor-ir__marker')) return NodeFilter.FILTER_REJECT;
          return n.nodeValue.includes(text) ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
        },
      });
      const n = walker.nextNode();
      if (!n) return 'NO_TEXT';
      const r = document.createRange();
      r.setStart(n, n.nodeValue.indexOf(text) + text.length);
      r.collapse(true);
      const s = getSelection();
      s.removeAllRanges();
      s.addRange(r);
      return 'ok';
    },
    { blockIndex, text }
  );
}

async function main() {
  const browser = await chromium.launch({ executablePath: EXE });
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 900 } });
  const page = await ctx.newPage();
  const errors = [];
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push('console: ' + m.text());
  });
  page.on('pageerror', (e) => errors.push('pageerror: ' + e.message));
  // 预期内的 409：导入任务互斥（需求 5）在 Node 侧单独验证，不走页面请求，故这里照常收集异常响应
  page.on('response', (r) => {
    if (r.status() >= 400) errors.push('HTTP ' + r.status() + ' ' + r.url());
  });
  // 标签功能已移除：收集全部请求 URL，供 [11a] 做网络级断言（不再请求 /api/tags，/api/tree 不带 tag=）
  const reqUrls = [];
  page.on('request', (r) => {
    if (r.url().includes('/api/')) reqUrls.push(r.url());
  });

  await page.goto(BASE + '/', { waitUntil: 'networkidle' });
  await page.waitForTimeout(500);

  // v2 隐藏根模型：全新数据目录里只有 root，不会有 inbox / notes。这里显式补两个普通目录，
  // 复现「旧数据迁移后」的顶层结构，后续大量用例都以它们为固定夹具。
  await page.evaluate(async () => {
    for (const p of ['root/inbox', 'root/notes']) {
      await fetch('/api/dirs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: p }) });
    }
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(300);

  console.log('\n[1] 启动');
  check('Vditor IR 已挂载', await page.evaluate(() => !!document.querySelector('#edVditor.vditor .vditor-ir pre.vditor-reset')));
  check(
    '目录树顶层是 inbox / notes',
    await page.evaluate(() => {
      const t = document.querySelector('#tree').innerText;
      return t.includes('inbox') && t.includes('notes');
    })
  );

  const noteId = await page.evaluate(
    async (md) =>
      (
        await (
          await fetch('/api/notes', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ dir: 'root/inbox', content: md, tags: [] }),
          })
        ).json()
      ).id,
    BASE_MD
  );

  console.log('\n[2] 工具条 10 按钮 × 选区三态');
  let r;
  r = await toolbarCase(page, noteId, '加粗：有选中包裹并保选区', {
    from: 0,
    to: 5,
    action: 'bold',
    expect: '**第一段文字**\n\n第二段文字\n',
  });
  check('加粗后仍选中原文', r && r.selAction === '第一段文字', r);
  await toolbarCase(page, noteId, '加粗：无选中→整行加粗', {
    from: 2,
    to: 2,
    action: 'bold',
    expect: '**第一段文字**\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '加粗：整行已粗体再点一次取消', {
    from: 2,
    to: 2,
    action: 'bold',
    again: true,
    expect: '第一段文字\n\n第二段文字\n',
  });
  r = await toolbarCase(page, noteId, '斜体', {
    from: 0,
    to: 5,
    action: 'italic',
    expect: '*第一段文字*\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '斜体：无选中→整行斜体', {
    from: 2,
    to: 2,
    action: 'italic',
    expect: '*第一段文字*\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '标题：二级菜单选 H2', { from: 2, to: 2, action: 'head', headLevel: 2, expect: '## 第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '标题：二级菜单选 H5', { from: 2, to: 2, action: 'head', headLevel: 5, expect: '##### 第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '引用', { from: 0, to: 0, action: 'quote', expect: '> 第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '无序列表（工具条直接按钮）', { from: 0, to: 0, action: 'ul', expect: '- 第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '有序列表（工具条直接按钮）', { from: 0, to: 0, action: 'ol', expect: '1. 第一段文字\n\n第二段文字\n' });
  // Lute 重新序列化任务项时会在 [ ] 后保留两个空格，落盘内容以 Lute 输出为准
  await toolbarCase(page, noteId, '任务列表（工具条直接按钮）', { from: 0, to: 0, action: 'task', expect: '- [ ]  第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '任务列表：再点一次取消', { from: 0, to: 0, action: 'task', again: true, expect: '第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '行内代码：无选中→整行代码', {
    from: 2,
    to: 2,
    action: 'code',
    expect: '`第一段文字`\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '行内代码：整行已是代码再点一次取消', {
    from: 2,
    to: 2,
    action: 'code',
    again: true,
    expect: '第一段文字\n\n第二段文字\n',
  });
  // 跨块选区 → 代码块（前后残余文字保留）
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 1, 10);
  await page.click('.tb[data-md="code"]');
  await page.waitForTimeout(300);
  const selBlock = await page.evaluate(() => getSelection().toString());
  const savedBlock = await saveAndGet(page, noteId);
  check(
    '跨行代码块：残余文字不丢且选中代码内容',
    savedBlock === '第\n\n```\n一段文字\n第二段文\n```\n\n字\n' && selBlock === '一段文字\n第二段文',
    { savedBlock, selBlock }
  );
  // 标题菜单选「正文」清除标题
  await toolbarCase(page, noteId, '标题菜单选正文清除标题', {
    from: 2,
    to: 2,
    action: 'head',
    headLevel: 0,
    expect: '第一段文字\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '引用再点一次取消', {
    from: 0,
    to: 0,
    action: 'quote',
    again: true,
    expect: '第一段文字\n\n第二段文字\n',
  });
  await toolbarCase(page, noteId, '链接：有选中→选 URL 占位', {
    from: 0,
    to: 5,
    action: 'link',
    type: 'example.com',
    expect: '[第一段文字](example.com)\n\n第二段文字\n',
  });
  r = await toolbarCase(page, noteId, '链接：无选中→整行变链接并选 URL 占位', {
    from: 2,
    to: 2,
    action: 'link',
    type: 'example.com',
    expect: '[第一段文字](example.com)\n\n第二段文字\n',
  });
  check('链接整行后 URL 占位仍被选中', r && r.selAction === 'https://', r);

  // 无选中整行格式：标题 / 列表项 / 引用 / 表格单元格 / 已有行内格式
  const lineFormatCase = async (name, md, blockIndex, text, action, expected, exact = true) => {
    await resetAndOpen(page, noteId, md);
    const pos = await caretInBlock(page, blockIndex, text);
    await page.click(`.tb[data-md="${action}"]`);
    await page.waitForTimeout(320);
    const saved = await saveAndGet(page, noteId);
    check(name, pos === 'ok' && (exact ? saved === expected : expected.test(saved)), { pos, saved, expected: String(expected) });
  };
  await lineFormatCase('整行加粗：标题', '# 标题一行\n', 0, '标题一行', 'bold', '# **标题一行**\n');
  await lineFormatCase('整行加粗：列表只影响当前项', '- 列表项一\n- 列表项二\n', 0, '列表项一', 'bold', '- **列表项一**\n- 列表项二\n');
  await lineFormatCase('整行加粗：引用内段落', '> 引用一行\n', 0, '引用一行', 'bold', '> **引用一行**\n');
  await lineFormatCase(
    '整行加粗：表格单元格',
    '| A | B |\n| --- | --- |\n| c1 | c2 |\n',
    0,
    'c1',
    'bold',
    /\|\s*\*\*c1\*\*\s*\|\s*c2\s*\|/,
    false
  );
  await lineFormatCase('整行加粗：行内已有粗体不产生断裂标记', '普通和**粗体**混合\n', 0, '混合', 'bold', '**普通和粗体混合**\n');
  await lineFormatCase('整行斜体：保留行内粗体', '普通和**粗体**混合\n', 0, '混合', 'italic', '*普通和**粗体**混合*\n');
  // 图片按钮：直接唤系统文件选择器，选完即上传并插入（不再插 attachments/ 占位）
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  const [fc1] = await Promise.all([
    page.waitForEvent('filechooser'),
    page.click('.tb[data-md="image"]'),
  ]);
  await fc1.setFiles({ name: 'pick.png', mimeType: 'image/png', buffer: Buffer.from(PNG_1X1, 'base64') });
  await page.waitForTimeout(1200);
  const imgSaved = await saveAndGet(page, noteId);
  const im = imgSaved.match(/^第一段文字\n\n!\[pick\]\((\/attachments\/\d{4}\/\d{2}\/[^)]+\.png)\)\n\n第二段文字\n$/);
  check('图片按钮：选图后另起一行插入', !!im, imgSaved);
  if (im) {
    const st = await page.evaluate(async (u) => (await fetch(u)).status, im[1]);
    check('选图插入的图片可访问', st === 200, st);
  }
  // 多选：按选择顺序依次插入
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  const [fc2] = await Promise.all([
    page.waitForEvent('filechooser'),
    page.click('.tb[data-md="image"]'),
  ]);
  await fc2.setFiles([
    { name: 'a.png', mimeType: 'image/png', buffer: Buffer.from(PNG_1X1, 'base64') },
    { name: 'b.png', mimeType: 'image/png', buffer: Buffer.from(PNG_1X1, 'base64') },
  ]);
  await page.waitForTimeout(1800);
  const multiImg = await saveAndGet(page, noteId);
  const ia = multiImg.indexOf('\n\n![a](/attachments/');
  const ib = multiImg.indexOf('\n\n![b](/attachments/');
  check(
    '图片按钮：多选按序各占一行插入',
    ia >= 0 && ib > ia && multiImg.startsWith('第一段文字\n\n') && multiImg.endsWith('\n\n第二段文字\n'),
    multiImg
  );
  r = await toolbarCase(page, noteId, '表格：二级菜单选 2×2，光标落第一个表头格', {
    from: 5,
    to: 5,
    action: 'table',
    tableSize: [2, 2],
    type: 'A',
    expect: '第一段文字\n\n\n| A | 列 2 |\n| - | ---- |\n|   |      |\n\n第二段文字\n',
  });
  // 表格二级菜单（方案 B）：8×8 网格 + 常用尺寸预设
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  await page.click('.tb[data-md="table"]');
  await page.waitForTimeout(250);
  const tmenu = await page.evaluate(() => {
    const cells = [...document.querySelectorAll('#tableMenu .tcell')];
    return {
      open: !!document.querySelector('#tableMenu'),
      cells: cells.length,
      maxR: Math.max(...cells.map((e) => +e.dataset.r)),
      maxC: Math.max(...cells.map((e) => +e.dataset.c)),
      presets: [...document.querySelectorAll('#tableMenu .tchip')].map((e) => e.dataset.preset),
    };
  });
  check(
    '表格菜单：8×8 网格与常用尺寸预设',
    tmenu.open && tmenu.cells === 64 && tmenu.maxR === 8 && tmenu.maxC === 8 && tmenu.presets.join(',') === '2,2,3,3,4,4,6,4',
    tmenu
  );
  // 悬停预览尺寸
  await page.hover('#tableMenu .tcell[data-r="3"][data-c="4"]');
  await page.waitForTimeout(120);
  const thover = await page.evaluate(() => ({
    big: document.querySelector('#tableMenu .tbig-dim').textContent.trim(),
    foot: document.querySelector('#tableMenu .tfoot').textContent.trim(),
    on: document.querySelectorAll('#tableMenu .tcell.on').length,
  }));
  check('表格菜单：悬停预览 3 × 4 行列数', thover.big === '3 × 4' && thover.foot.includes('3 行 × 4 列') && thover.on === 12, thover);
  // 拖动选择 5 行 × 3 列后松手插入
  const c11 = await page.locator('#tableMenu .tcell[data-r="1"][data-c="1"]').boundingBox();
  const c53 = await page.locator('#tableMenu .tcell[data-r="5"][data-c="3"]').boundingBox();
  await page.mouse.move(c11.x + c11.width / 2, c11.y + c11.height / 2);
  await page.mouse.down();
  await page.mouse.move(c53.x + c53.width / 2, c53.y + c53.height / 2, { steps: 6 });
  await page.waitForTimeout(120);
  const dragDim = await page.evaluate(() => document.querySelector('#tableMenu .tbig-dim')?.textContent.trim());
  await page.mouse.up();
  await page.waitForTimeout(300);
  const dragSaved = await saveAndGet(page, noteId);
  const dragLines = dragSaved.split('\n').filter((l) => l.startsWith('|'));
  check(
    '表格菜单：拖动 5 行 3 列松手插入，菜单关闭',
    dragDim === '5 × 3' && dragLines.length === 6 && dragLines[0].includes('列 3') && !(await page.evaluate(() => !!document.querySelector('#tableMenu'))),
    { dragDim, dragLines }
  );
  // 常用尺寸预设 4×4 一键插入
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  await page.click('.tb[data-md="table"]');
  await page.waitForTimeout(200);
  await page.click('#tableMenu .tchip[data-preset="4,4"]');
  await page.waitForTimeout(300);
  const presetSaved = await saveAndGet(page, noteId);
  const presetLines = presetSaved.split('\n').filter((l) => l.startsWith('|'));
  check(
    '表格菜单：预设 4×4 插入 4 列 4 行表格',
    presetSaved.startsWith('第一段文字\n\n') && presetLines.length === 5 && presetLines[0].includes('列 4'),
    { presetLines }
  );
  // Esc 关闭菜单，不插入表格
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  await page.click('.tb[data-md="table"]');
  await page.waitForTimeout(200);
  await page.keyboard.press('Escape');
  await page.waitForTimeout(200);
  check('表格菜单：Esc 关闭', !(await page.evaluate(() => !!document.querySelector('#tableMenu'))));

  console.log('\n[3] 撤销回到原文');
  await toolbarCase(page, noteId, '加粗后 Ctrl+Z', {
    from: 0,
    to: 5,
    action: 'bold',
    undo: true,
    expect: '第一段文字\n\n第二段文字\n',
  });

  console.log('\n[3b] 撤销不多退一步（输入后立刻 Ctrl+Z）');
  await resetAndOpen(page, noteId, '撤销基线\n');
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('AAA');
  await page.waitForTimeout(1100); // 等这一次编辑进入撤销栈
  await page.keyboard.type('BBB');
  await page.waitForTimeout(80); // 不等 undoDelay(800ms) 快照，立刻撤销
  await page.keyboard.press('Control+z');
  await page.waitForTimeout(400);
  const undoMd = await saveAndGet(page, noteId);
  check(
    'Ctrl+Z 只回退最后一次编辑，不多退一步',
    undoMd.startsWith('撤销基线') && undoMd.includes('AAA') && !undoMd.includes('BBB'),
    { got: undoMd }
  );

  console.log('\n[4] 保存按钮：三态与手动保存');
  await resetAndOpen(page, noteId, BASE_MD);
  const toolsLeft0 = await page.evaluate(() => document.querySelector('#mdTools').getBoundingClientRect().left);
  const saveBtn0 = await page.evaluate(() => {
    const b = document.querySelector('#saveState');
    return { tag: b.tagName, state: b.dataset.state, text: document.querySelector('#saveText').textContent, w: b.getBoundingClientRect().width };
  });
  check('保存状态是可点击按钮，打开已有笔记（静默锁定）时显示「只读」', saveBtn0.tag === 'BUTTON' && saveBtn0.state === 'readonly' && saveBtn0.text === '只读', saveBtn0);
  // 点「只读」按钮即解锁：按钮回到「已保存」、编辑区可编辑并拿到焦点
  await page.click('#saveState');
  await page.waitForTimeout(200);
  const unlockBtn = await page.evaluate(() => ({
    state: document.querySelector('#saveState').dataset.state,
    text: document.querySelector('#saveText').textContent,
    ce: document.querySelector('#edVditor .vditor-ir pre.vditor-reset').getAttribute('contenteditable'),
    active: !!document.activeElement.closest('#edVditor'),
  }));
  check('点「只读」按钮解锁后变「已保存」并聚焦编辑区', unlockBtn.state === 'saved' && unlockBtn.text === '已保存' && unlockBtn.ce === 'true' && unlockBtn.active, unlockBtn);
  await page.mouse.move(2, 2); // 鼠标移开，避免 hover 背景干扰下面的无框样式断言

  // 方案 A（无框状态点）：6px 圆点 + 文案，无勾图标、无实心金块，四态同宽
  const sbLook = await page.evaluate(async () => {
    const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
    const b = document.querySelector('#saveState');
    const dot = b.querySelector('.dot');
    const spin = b.querySelector('.spin');
    const cs = getComputedStyle(b);
    const dotCs = dot ? getComputedStyle(dot) : null;
    const keep = b.dataset.state;
    // 四态宽度（逐态切换并等过渡跑完，量完还原）
    const widths = {};
    for (const st of ['saved', 'dirty', 'saving', 'empty']) {
      b.setAttribute('data-state', st);
      await sleep(200);
      widths[st] = Math.round(b.getBoundingClientRect().width * 100) / 100;
    }
    // 各态圆点 / spinner 的最终样式（过渡 160ms，切完要等一下再读）
    b.setAttribute('data-state', 'saved');
    await sleep(220);
    const savedDot = getComputedStyle(dot).backgroundColor;
    b.setAttribute('data-state', 'dirty');
    await sleep(220);
    const dirtyDot = getComputedStyle(dot);
    const dirtyShadow = dirtyDot.boxShadow;
    const dirtyDotColor = dirtyDot.backgroundColor;
    const dirtyFontWeight = getComputedStyle(b).fontWeight;
    b.setAttribute('data-state', 'empty');
    await sleep(220);
    const emptyDot = getComputedStyle(dot);
    const emptyBg = emptyDot.backgroundColor;
    const emptyBorder = emptyDot.borderTopWidth;
    b.setAttribute('data-state', 'saving');
    await sleep(220);
    const savingSpin = getComputedStyle(spin).display;
    const savingDot = getComputedStyle(dot).display;
    b.setAttribute('data-state', keep);
    await sleep(200);
    return {
      hasDot: !!dot,
      hasSpin: !!spin,
      legacyCheck: !!b.querySelector('.ic-saved'),
      dotSize: dotCs ? dotCs.width + 'x' + dotCs.height : '',
      dotRadius: dotCs ? dotCs.borderRadius : '',
      btnBg: cs.backgroundColor,
      btnBorderColor: cs.borderTopColor,
      btnHeight: Math.round(b.getBoundingClientRect().height),
      savedDot,
      dirtyShadow,
      dirtyDotColor,
      dirtyFontWeight,
      emptyBg,
      emptyBorder,
      savingSpin,
      savingDot,
      widths,
    };
  });
  check(
    '保存按钮（A 方案）：无框无勾，只有 6px 圆点 + 文案',
    sbLook.hasDot &&
      sbLook.hasSpin &&
      !sbLook.legacyCheck &&
      sbLook.dotSize === '6pxx6px' &&
      sbLook.dotRadius === '50%' &&
      sbLook.btnBg === 'rgba(0, 0, 0, 0)' &&
      sbLook.btnBorderColor === 'rgba(0, 0, 0, 0)' &&
      sbLook.btnHeight >= 24,
    sbLook
  );
  check(
    '保存按钮（A 方案）：脏态金点带光圈且不加粗、空态空心圈、保存中显示 spinner',
    sbLook.dirtyShadow.includes('rgb') &&
      !sbLook.dirtyShadow.startsWith('rgba(0, 0, 0, 0)') &&
      sbLook.dirtyDotColor !== sbLook.savedDot &&
      sbLook.dirtyFontWeight === '400' &&
      sbLook.emptyBg === 'rgba(0, 0, 0, 0)' &&
      parseFloat(sbLook.emptyBorder) > 0 &&
      sbLook.savingSpin !== 'none' &&
      sbLook.savingDot === 'none',
    sbLook
  );
  check(
    '保存按钮（A 方案）：四态宽度一致，切换不跳动',
    new Set(Object.values(sbLook.widths)).size === 1,
    sbLook.widths
  );
  await page.evaluate(() => getSelection().removeAllRanges());
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('X');
  await page.waitForTimeout(900);
  const dirty = await page.evaluate(() => ({
    state: document.querySelector('#saveState').dataset.state,
    text: document.querySelector('#saveText').textContent,
    left: document.querySelector('#mdTools').getBoundingClientRect().left,
    w: document.querySelector('#saveState').getBoundingClientRect().width,
  }));
  check('输入后按钮变脏态「保存」', dirty.state === 'dirty' && dirty.text === '保存', dirty);
  // 手动点击保存按钮（手机端没有 Ctrl+S，全靠它）
  await page.click('#saveState');
  await page.waitForTimeout(1800);
  const saved = await page.evaluate(async (id) => ({
    state: document.querySelector('#saveState').dataset.state,
    text: document.querySelector('#saveText').textContent,
    left: document.querySelector('#mdTools').getBoundingClientRect().left,
    w: document.querySelector('#saveState').getBoundingClientRect().width,
    content: (await (await fetch('/api/notes/' + id)).json()).content,
  }), noteId);
  check('点保存按钮后落盘并回到「已保存」', saved.state === 'saved' && saved.text === '已保存' && saved.content.trimEnd().endsWith('X'), saved);
  check('保存按钮宽度固定，工具条不随状态跳动', saveBtn0.w === dirty.w && dirty.w === saved.w && dirty.left === toolsLeft0 && saved.left === toolsLeft0, {
    saveBtn0: saveBtn0.w,
    dirty: dirty.w,
    saved: saved.w,
    toolsLeft0,
    dirtyLeft: dirty.left,
    savedLeft: saved.left,
  });

  console.log('\n[5] 空稿不落盘');
  const before = (await apiGet(page, '/api/notes?limit=200')).body.items.length;
  await page.click('#newBtn');
  await page.waitForTimeout(300);
  const emptyState = await page.evaluate(() => ({
    state: document.querySelector('#saveState').dataset.state,
    text: document.querySelector('#saveText').textContent,
  }));
  await page.click('#newBtn');
  await page.waitForTimeout(400);
  const after = (await apiGet(page, '/api/notes?limit=200')).body.items.length;
  check('空稿状态文案', emptyState.state === 'empty' && emptyState.text === '空笔记', emptyState);
  check('空稿切走不产生文件', before === after, { before, after });

  console.log('\n[6] 源码模式（点顶栏按钮 / Ctrl+E 切换，纯文本可直接编辑）');
  await resetAndOpen(page, noteId, '# 我的标题\n\n正文段落 #工作 结束\n');
  const srcBtn0 = await page.evaluate(() => {
    const b = document.querySelector('#sourceBtn');
    if (!b) return null;
    return {
      pressed: b.getAttribute('aria-pressed'),
      on: b.classList.contains('is-on'),
      title: b.title,
      aria: b.getAttribute('aria-label'),
      icon: b.querySelector('use')?.getAttribute('href'),
      oldPreviewBtn: !!document.querySelector('#previewBtn'),
    };
  });
  check(
    '顶栏是源码模式按钮（icon code / title / aria-label / 初始未激活）',
    !!srcBtn0 &&
      srcBtn0.pressed === 'false' &&
      !srcBtn0.on &&
      srcBtn0.icon === '#i-code' &&
      srcBtn0.title === '源码模式（Ctrl+E）' &&
      srcBtn0.aria === '源码模式' &&
      !srcBtn0.oldPreviewBtn,
    srcBtn0
  );
  // 点顶栏按钮进入源码模式
  await page.click('#sourceBtn');
  await waitSource(page, true);
  const src1 = await page.evaluate(async (id) => {
    const ta = document.querySelector('#srcInput');
    const btn = document.querySelector('#sourceBtn');
    return {
      exists: !!ta,
      visible: ta ? ta.getBoundingClientRect().height > 0 : false,
      value: ta ? ta.value : '',
      focused: ta ? document.activeElement === ta : false,
      lines: ta ? ta.value.split('\n').length : -1,
      gutter: document.querySelectorAll('#srcPane .src-gutter span').length,
      gutterText: [...document.querySelectorAll('#srcPane .src-gutter span')]
        .map((e) => e.textContent.trim())
        .join(','),
      edHidden: document.querySelector('#edWrap').hidden,
      toolsHidden: document.querySelector('#mdTools').hidden,
      pressed: btn.getAttribute('aria-pressed'),
      on: btn.classList.contains('is-on'),
      bg: getComputedStyle(btn).backgroundColor,
      color: getComputedStyle(btn).color,
      oldPreview: !!document.querySelector('#preview'),
      noteContent: (await (await fetch('/api/notes/' + id)).json()).content,
    };
  }, noteId);
  check(
    '源码态：纯文本面板可见并自动聚焦、Vditor 编辑区隐藏、格式工具条隐藏、旧的只读预览已移除',
    src1.exists && src1.visible && src1.focused && src1.edHidden && src1.toolsHidden && !src1.oldPreview,
    src1
  );
  check(
    '源码态：按钮激活（金色幽灵高亮 + aria-pressed）',
    src1.pressed === 'true' && src1.on && src1.bg !== 'rgba(0, 0, 0, 0)',
    { pressed: src1.pressed, on: src1.on, bg: src1.bg, color: src1.color }
  );
  check(
    '源码文本 = 笔记 Markdown 原文（# 标题与 #标签 原样显示）',
    src1.value === '# 我的标题\n\n正文段落 #工作 结束\n' && src1.value === src1.noteContent,
    { got: src1.value, noteContent: src1.noteContent }
  );
  check(
    '源码态：行号数量 = 逻辑行数，且从 1 开始',
    src1.gutter === src1.lines && src1.gutterText === ['1', '2', '3', '4'].join(','),
    { gutter: src1.gutter, lines: src1.lines, txt: src1.gutterText, focused: src1.focused }
  );
  // 源码态直接改 Markdown → Ctrl+S 落盘
  await page.evaluate(() => {
    const ta = document.querySelector('#srcInput');
    ta.focus();
    ta.setSelectionRange(ta.value.length, ta.value.length);
  });
  await page.keyboard.type('\n\n源码新增段落');
  await page.waitForTimeout(350);
  const srcDirty = await page.evaluate(() => ({
    state: document.querySelector('#saveState').dataset.state,
    text: document.querySelector('#saveText').textContent,
    gutter: document.querySelectorAll('#srcPane .src-gutter span').length,
    value: document.querySelector('#srcInput').value,
  }));
  await page.keyboard.press('Control+s');
  await page.waitForTimeout(1600);
  const srcSaved = await page.evaluate(
    async (id) => (await (await fetch('/api/notes/' + id)).json()).content,
    noteId
  );
  check(
    '源码态输入标为未保存并 Ctrl+S 落盘，行号随逻辑行数更新',
    srcDirty.state === 'dirty' &&
      srcSaved.includes('源码新增段落') &&
      srcSaved.includes('# 我的标题') &&
      srcSaved === srcDirty.value &&
      srcDirty.gutter === srcSaved.split('\n').length,
    { state: srcDirty.state, gutter: srcDirty.gutter, savedLines: srcSaved.split('\n').length, saved: srcSaved }
  );
  // Ctrl+E 切回编辑：文本回填 Vditor
  await page.keyboard.press('Control+e');
  await waitSource(page, false);
  const backToIr = await page.evaluate(() => {
    const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    const btn = document.querySelector('#sourceBtn');
    return {
      srcHidden: document.querySelector('#srcPane').hidden,
      edHidden: document.querySelector('#edWrap').hidden,
      pressed: btn.getAttribute('aria-pressed'),
      on: btn.classList.contains('is-on'),
      text: pre ? pre.innerText : '',
    };
  });
  check(
    'Ctrl+E 返回编辑态：纯文本隐藏、Vditor 可见、按钮取消激活',
    backToIr.srcHidden && !backToIr.edHidden && backToIr.pressed === 'false' && !backToIr.on,
    backToIr
  );
  check('切回编辑后 Vditor 拿到的是源码里改过的内容', backToIr.text.includes('源码新增段落'), backToIr.text.slice(0, 160));
  // Ctrl+E 也能进入源码模式
  await page.keyboard.press('Control+e');
  await waitSource(page, true);
  const srcAgain = await page.evaluate(() => ({
    edHidden: document.querySelector('#edWrap').hidden,
    toolsHidden: document.querySelector('#mdTools').hidden,
    value: document.querySelector('#srcInput')?.value || '',
  }));
  check(
    'Ctrl+E 进入源码模式，文本与刚编辑的内容一致',
    srcAgain.edHidden && srcAgain.toolsHidden && srcAgain.value.includes('源码新增段落'),
    { edHidden: srcAgain.edHidden, toolsHidden: srcAgain.toolsHidden, tail: srcAgain.value.slice(-40) }
  );
  await page.click('#sourceBtn');
  await waitSource(page, false);
  check(
    '再点按钮回到编辑态',
    await page.evaluate(
      () =>
        document.querySelector('#srcPane').hidden === true && document.querySelector('#edWrap').hidden === false
    )
  );
  // 空笔记：源码态保留占位文案
  await page.click('#newBtn');
  await page.waitForTimeout(300);
  await page.keyboard.press('Control+e');
  await waitSource(page, true);
  const srcEmpty = await page.evaluate(() => {
    const ta = document.querySelector('#srcInput');
    return { value: ta ? ta.value : null, placeholder: ta ? ta.placeholder : '', visible: ta ? ta.offsetHeight > 0 : false };
  });
  check(
    '空笔记源码态：文本为空且保留占位文案',
    srcEmpty.visible && srcEmpty.value === '' && srcEmpty.placeholder === '开始写正文…',
    srcEmpty
  );
  await page.keyboard.press('Control+e');
  await waitSource(page, false);

  console.log('\n[7] 粘贴图片上传');
  await resetAndOpen(page, noteId, '图片\n');
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.waitForTimeout(150);
  await page.evaluate(async (b64) => {
    const bin = atob(b64);
    const arr = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) arr[i] = bin.charCodeAt(i);
    const file = new File([arr], 'shot.png', { type: 'image/png' });
    const dt = new DataTransfer();
    dt.items.add(file);
    const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    el.focus();
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true }));
  }, PNG_1X1);
  await page.waitForTimeout(1400);
  const afterPaste = await saveAndGet(page, noteId);
  const m = afterPaste.match(/!\[[^\]]*\]\((\/attachments\/[^)]+)\)/);
  check('正文写入了 attachments 路径', !!m, afterPaste);
  if (m) {
    const st = await page.evaluate(async (u) => (await fetch(u)).status, m[1]);
    check('上传的图片可访问', st === 200, st);
  }
  await page.keyboard.press('Control+e');
  await waitSource(page, true);
  const imgSrc = await page.evaluate(() => {
    const ta = document.querySelector('#srcInput');
    return { edHidden: document.querySelector('#edWrap').hidden, value: ta ? ta.value : '' };
  });
  check(
    '源码模式里能看到刚插入的 attachments 图片路径',
    imgSrc.edHidden && /!\[[^\]]*\]\(\/attachments\/[^)]+\)/.test(imgSrc.value),
    imgSrc.value.slice(0, 200)
  );
  const imgRef = imgSrc.value.match(/!\[[^\]]*\]\((\/attachments\/[^)]+)\)/);
  if (imgRef) {
    const stImg = await page.evaluate(async (u) => (await fetch(u)).status, imgRef[1]);
    check('源码里的图片地址可直接访问', stImg === 200, stImg);
  }
  await page.keyboard.press('Control+e');
  await waitSource(page, false);

  console.log('\n[8] 回收站：删除 / 恢复 / 彻底删除');
  await resetAndOpen(page, noteId, '回收测试\n');
  await page.click('#deleteBtn');
  await page.waitForTimeout(1400);
  let trash = (await apiGet(page, '/api/trash')).body.items;
  check('删除后进回收站', trash.some((t) => t.id === noteId), trash);
  await page.click('#setBtn');
  await page.waitForTimeout(200);
  await page.click('#setTrash');
  await page.waitForTimeout(600);
  const tv = await page.evaluate(() => ({
    viewTrash: document.body.classList.contains('view-trash'),
    text: document.querySelector('#trashView').innerText,
  }));
  check('回收站视图显示条目与剩余天数', tv.viewTrash && tv.text.includes('剩 30 天'), tv.text.slice(0, 120));
  await page.click('.trash-row [data-act="restore"]');
  await page.waitForTimeout(1400);
  trash = (await apiGet(page, '/api/trash')).body.items;
  check('恢复后回收站为空', trash.length === 0, trash);
  await page.click('#trashBack');
  await page.waitForTimeout(300);

  // 彻底删除：另建一篇删掉，再在回收站视图里彻底删除（带二次确认）
  const note2 = await page.evaluate(async () => {
    const n = await (
      await fetch('/api/notes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dir: 'root/inbox', content: '待彻底删除\n', tags: [] }),
      })
    ).json();
    await fetch('/api/notes/' + n.id, { method: 'DELETE' });
    return n.id;
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(500);
  await page.click('#setBtn');
  await page.waitForTimeout(200);
  await page.click('#setTrash');
  await page.waitForTimeout(500);
  await page.click('.trash-row [data-act="destroy"]');
  await page.waitForTimeout(350);
  const confirmShown = await page.evaluate(() => document.querySelector('#confirm').classList.contains('open'));
  await page.click('#confirmYes');
  await page.waitForTimeout(1400);
  trash = (await apiGet(page, '/api/trash')).body.items;
  const stDestroyed = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).status, note2);
  check('彻底删除需二次确认并生效', confirmShown && trash.length === 0 && stDestroyed === 404, {
    confirmShown,
    trash,
    stDestroyed,
  });
  errors.length = 0; // 上面故意探测了已彻底删除笔记的 404
  await page.click('#trashBack');
  await page.waitForTimeout(300);

  console.log('\n[8b] 删除当前笔记后自动打开同目录相邻笔记');
  const delDir = 'root/inbox';
  const delNotes = await page.evaluate(async (dir) => {
    const out = [];
    for (const t of ['邻居A', '邻居B', '邻居C']) {
      const r = await fetch('/api/notes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dir, content: t + '\n', tags: [] }),
      });
      out.push((await r.json()).id);
    }
    return out;
  }, delDir);
  const neighbor = await page.evaluate(async (dir) => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const find = (list) => {
      for (const n of list) {
        if (n.path === dir) return n;
        const hit = find(n.dirs);
        if (hit) return hit;
      }
      return null;
    };
    const node = find(roots);
    const ids = node ? node.notes.map((n) => n.id) : [];
    const i = 1;
    return { ids, cur: ids[i], expect: ids[i + 1] || ids[i - 1] || null };
  }, delDir);
  await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: neighbor.cur, dir: delDir, tag: null });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(700);
  await page.click('#deleteBtn');
  // 删除当前笔记 → 树重绘 + 自动打开同目录相邻笔记（api.getNote）。
  // 注意：要等「相邻那篇」变成 aria-current，而不是等到「树里有一行 aria-current」——
  // 后者在删除完成前就成立（那时还是被删的那篇），等于没等。
  if (neighbor.expect) {
    await waitUntil(
      async () =>
        (await page.evaluate(() => document.querySelector('.tree-note[aria-current="true"]')?.dataset.id || null)) ===
        neighbor.expect,
      6000
    );
  }
  const afterDel = await page.evaluate(() => ({
    cur: document.querySelector('.tree-note[aria-current="true"]')?.dataset.id || null,
    noteShown: !document.querySelector('#editorWrap')?.hidden,
  }));
  check(
    '删除当前笔记后打开同目录相邻笔记',
    !!neighbor.expect && afterDel.cur === neighbor.expect && afterDel.noteShown,
    { neighbor, afterDel, delNotes }
  );

  console.log('\n[9] 主题切换与会话偏好');
  await page.click('#setBtn');
  await page.waitForTimeout(200);
  await page.click('#setPop .seg-btn[data-theme-val="light"]');
  await page.waitForTimeout(600);
  const light = await page.evaluate(async () => ({
    html: document.documentElement.dataset.theme,
    vdDark: document.querySelector('#edVditor').classList.contains('vditor--dark'),
    href: document.querySelector('#vditorContentTheme')?.getAttribute('href'),
    ui: await (await fetch('/api/ui')).json(),
  }));
  check(
    '浅色主题：Vditor 同步换肤并写入 /api/ui',
    light.html === 'light' && !light.vdDark && light.href.includes('light.css') && light.ui.theme === 'light',
    light
  );
  await page.click('#setPop .seg-btn[data-theme-val="dark"]');
  await page.waitForTimeout(400);
  // 外观「自动」跟随系统深浅色
  await page.emulateMedia({ colorScheme: 'light' });
  await page.click('#setPop .seg-btn[data-theme-val="auto"]');
  await page.waitForTimeout(500);
  const autoLight = await page.evaluate(async () => ({
    html: document.documentElement.dataset.theme,
    vdDark: document.querySelector('#edVditor').classList.contains('vditor--dark'),
    ui: (await (await fetch('/api/ui')).json()).theme,
  }));
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.waitForTimeout(450);
  const autoDark = await page.evaluate(() => ({
    html: document.documentElement.dataset.theme,
    vdDark: document.querySelector('#edVditor').classList.contains('vditor--dark'),
  }));
  check(
    '外观自动：跟随系统浅色 / 深色并写入 /api/ui',
    autoLight.html === 'light' && !autoLight.vdDark && autoLight.ui === 'auto' && autoDark.html === 'dark' && autoDark.vdDark,
    { autoLight, autoDark }
  );
  await page.emulateMedia({ colorScheme: 'light' });
  await page.click('#setPop .seg-btn[data-theme-val="dark"]');
  await page.waitForTimeout(400);
  await page.keyboard.press('Escape');
  await page.waitForTimeout(200);

  console.log('\n[10] 左侧目录 UI：搜索框 / 收起展开全部 / 目录行 + 新建子目录');
  const railUi = await page.evaluate(() => ({
    searchPh: document.querySelector('#railSearch').placeholder,
    searchLabel: document.querySelector('#railSearch').getAttribute('aria-label'),
    newDirBtn: !!document.querySelector('#newDirBtn'),
    foldBtn: !!document.querySelector('#foldAllBtn'),
    unfoldBtn: !!document.querySelector('#unfoldAllBtn'),
    foldTitle: document.querySelector('#foldAllBtn')?.title,
    unfoldTitle: document.querySelector('#unfoldAllBtn')?.title,
    foldIcon: document.querySelector('#foldAllBtn use')?.getAttribute('href'),
    unfoldIcon: document.querySelector('#unfoldAllBtn use')?.getAttribute('href'),
    treeText: document.querySelector('#tree').innerText,
  }));
  check(
    '搜索框 placeholder 为「搜索…」',
    railUi.searchPh === '搜索…' && railUi.searchLabel === '搜索笔记',
    railUi.searchPh
  );
  check(
    '树头去掉「+ 目录」按钮，改为收起全部 / 展开全部两个独立图标按钮',
    !railUi.newDirBtn &&
      railUi.foldBtn &&
      railUi.unfoldBtn &&
      railUi.foldTitle === '收起全部' &&
      railUi.unfoldTitle === '展开全部' &&
      railUi.foldIcon === '#i-chevrons-down-up' &&
      railUi.unfoldIcon === '#i-chevrons-up-down',
    railUi
  );
  check('目录树里不再出现「空目录」文字', !railUi.treeText.includes('空目录'), railUi.treeText.slice(0, 160));
  await page.click('#foldAllBtn');
  await page.waitForTimeout(300);
  const folded = await page.evaluate(() => ({
    open: document.querySelectorAll('.tree-dir.is-open').length,
    total: document.querySelectorAll('.tree-dir').length,
  }));
  check('收起全部：所有目录折叠', folded.total > 0 && folded.open === 0, folded);
  await page.click('#unfoldAllBtn');
  await page.waitForTimeout(300);
  const unfolded = await page.evaluate(() => ({
    open: document.querySelectorAll('.tree-dir.is-open').length,
    closed: document.querySelectorAll('.tree-dir:not(.is-open)').length,
  }));
  check('展开全部：所有目录展开', unfolded.open > 0 && unfolded.closed === 0, unfolded);

  // 目录行 + 号 → 在该目录下就地新建子目录：Esc 取消不建目录
  await page.hover('.tree-dir[data-dir="root/notes"]');
  await page.click('.tree-dir[data-dir="root/notes"] .row-add');
  await page.waitForTimeout(300);
  const rowAdd = await page.evaluate(() => {
    const i = document.querySelector('.newdir-input');
    const add = document.querySelector('.tree-dir[data-dir="root/notes"] .row-add');
    return {
      exists: !!i,
      focused: document.activeElement === i,
      placeholder: i ? i.placeholder : '',
      parent: i ? i.dataset.parent : '',
      title: add?.title,
      aria: add?.getAttribute('aria-label'),
    };
  });
  check(
    '目录行 + 号：title「新建子目录」并就地出现子目录输入行（自动聚焦）',
    rowAdd.exists &&
      rowAdd.focused &&
      rowAdd.parent === 'root/notes' &&
      rowAdd.placeholder === '子目录名，可用 / 分层' &&
      rowAdd.title === '新建子目录' &&
      rowAdd.aria === '在 root/notes 下新建子目录',
    rowAdd
  );
  await page.keyboard.type('不该建');
  await page.keyboard.press('Escape');
  await page.waitForTimeout(400);
  const escCancel = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const notes = roots.find((r) => r.path === 'root/notes');
    return { input: !!document.querySelector('.newdir-input'), dirs: notes.dirs.map((d) => d.path) };
  });
  check('子目录输入行 Esc 取消，不创建目录', !escCancel.input && !escCancel.dirs.includes('root/notes/不该建'), escCancel);

  // Enter 确认：支持 a/b 嵌套（点 inbox 的 + 输入 测试目录/子 → inbox/测试目录/子）
  await page.hover('.tree-dir[data-dir="root/inbox"]');
  await page.click('.tree-dir[data-dir="root/inbox"] .row-add');
  await page.waitForTimeout(300);
  await page.keyboard.type('测试目录/子');
  await page.keyboard.press('Enter');
  // 建目录要等「POST 建好 + createDir 内部 refreshTree + 输入行关闭」这一串都完成
  await waitUntil(
    async () =>
      (await page.evaluate(() => !document.querySelector('.newdir-input'))) &&
      (await page.evaluate(() => (document.querySelector('#tree')?.innerText || '').includes('测试目录')))
  );
  const createdDir = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const inbox = roots.find((r) => r.path === 'root/inbox');
    const a = inbox.dirs.find((d) => d.path === 'root/inbox/测试目录');
    return {
      hasParent: !!a,
      hasChild: !!a && a.dirs.some((d) => d.path === 'root/inbox/测试目录/子'),
      inputClosed: !document.querySelector('.newdir-input'),
      treeText: document.querySelector('#tree').innerText,
    };
  });
  check(
    '在 inbox 下新建分级子目录 inbox/测试目录/子，输入行关闭且树里显示',
    createdDir.hasParent && createdDir.hasChild && createdDir.inputClosed && createdDir.treeText.includes('测试目录'),
    createdDir.treeText.slice(0, 200)
  );

  // 去掉「+ 目录」按钮后，命令面板的「新建目录」仍走 Rail 顶部输入框（openDirInput 流程未破坏）
  await page.keyboard.press('Control+k');
  await page.waitForTimeout(400);
  await page.click('.palette-item:has-text("新建目录")');
  await page.waitForTimeout(400);
  const topInput = await page.evaluate(() => {
    const i = document.querySelector('#newDirInput');
    return { exists: !!i, focused: document.activeElement === i, placeholder: i ? i.placeholder : '' };
  });
  check(
    '命令面板「新建目录」仍弹出 Rail 顶部输入框并自动聚焦',
    topInput.exists && topInput.focused && topInput.placeholder === '目录名，可用 / 分层',
    topInput
  );
  await page.keyboard.type('命令建');
  await page.keyboard.press('Enter');
  await page.waitForTimeout(800);
  const cmdDirs = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const out = [];
    const walk = (list) => list.forEach((n) => { out.push(n.path); walk(n.dirs); });
    walk(roots);
    return out;
  });
  check(
    '顶部输入框在当前目录（prefs.dir）下建出目录',
    cmdDirs.includes('root/inbox/测试目录/子/命令建'),
    cmdDirs
  );

  await resetAndOpen(page, noteId, '移动测试\n');
  await page.click('#dirPick');
  await page.waitForTimeout(300);
  await page.click('#dirPop .pop-item[data-dir="root/inbox/测试目录/子"]');
  await page.waitForTimeout(800);
  const stSame = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).status, noteId);
  const movedNote = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).json(), noteId);
  check(
    '移动笔记后 id 不变、dir 跟随目录',
    stSame === 200 && movedNote.dir === 'root/inbox/测试目录/子',
    { stSame, dir: movedNote.dir }
  );
  await page.evaluate(
    (id) =>
      fetch('/api/notes/move', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id, dir: 'root/inbox', index: 0 }),
      }),
    noteId
  );
  await page.evaluate(async (id) => fetch('/api/notes/' + id, { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ content: '第一段文字\n\n第二段文字\n', tags: [] }) }), noteId);

  console.log('\n[10b] 目录树拖拽排序');
  const dragIds = await page.evaluate(async () => {
    const mk = async (content) => {
      const r = await fetch('/api/notes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dir: 'root/inbox', content, tags: [] }),
      });
      return (await r.json()).id;
    };
    return { a: await mk('拖拽甲\n'), b: await mk('拖拽乙\n') };
  });
  // 新笔记落顶部：顺序 [乙, 甲]
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(600);
  const inboxIds = () =>
    page.evaluate(async () => {
      const roots = (await (await fetch('/api/tree')).json()).root.dirs;
      return roots.find((r) => r.path === 'root/inbox').notes.map((n) => n.id);
    });
  let order = await inboxIds();
  check('新笔记落在目录顶部', order[0] === dragIds.b && order[1] === dragIds.a, order);
  // 把「甲」拖到「乙」上半部分 → 甲排到乙前面
  await synthDrag(page, `.tree-note[data-id="${dragIds.a}"]`, `.tree-note[data-id="${dragIds.b}"]`, 'before');
  order = await inboxIds();
  check('拖拽笔记同目录重排', order[0] === dragIds.a && order[1] === dragIds.b, order);
  // 把「甲」拖进 测试目录/子（拖到目录行中部）
  await synthDrag(page, `.tree-note[data-id="${dragIds.a}"]`, `.tree-dir[data-dir="root/inbox/测试目录/子"]`, 'into');
  const afterDrop = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).json(), dragIds.a);
  check('拖拽笔记跨目录移动', afterDrop.dir === 'root/inbox/测试目录/子', afterDrop.dir);
  // 把子目录拖到 notes 顶层（跨父移动）
  await synthDrag(page, `.tree-dir[data-dir="root/inbox/测试目录/子"]`, `.tree-dir[data-dir="root/notes"]`, 'into');
  const dirMoved = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const notesRoot = roots.find((r) => r.path === 'root/notes');
    return notesRoot.dirs.map((d) => d.path);
  });
  check('拖拽目录跨父移动', dirMoved.includes('root/notes/子'), dirMoved);
  // 清理拖拽测试数据，不影响后续用例
  await page.evaluate(
    async ({ a, b }) => {
      await fetch('/api/notes/' + a, { method: 'DELETE' });
      await fetch('/api/notes/' + b, { method: 'DELETE' });
    },
    dragIds
  );
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(500);

  console.log('\n[10c] 空目录：不显示占位文字，但仍可把笔记拖进去');
  const emptyDir = 'root/inbox/空拖目录';
  await page.evaluate(
    async (d) =>
      fetch('/api/dirs', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ path: d }),
      }),
    emptyDir
  );
  const emptyNoteId = await page.evaluate(async () => {
    const r = await fetch('/api/notes', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ dir: 'root/notes', content: '拖入测试笔记\n', tags: [] }),
    });
    return (await r.json()).id;
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(600);
  const emptySlot = await page.evaluate(() => {
    const slot = document.querySelector('.tree-empty-slot[data-empty-dir="root/inbox/空拖目录"]');
    const r = slot ? slot.getBoundingClientRect() : null;
    return {
      exists: !!slot,
      h: r ? r.height : 0,
      text: slot ? slot.textContent.trim() : null,
      treeText: document.querySelector('#tree').innerText,
    };
  });
  check(
    '空目录不显示「空目录」文字，但保留可放置的空白区域',
    emptySlot.exists && emptySlot.h > 0 && emptySlot.h <= 20 && emptySlot.text === '' && !emptySlot.treeText.includes('空目录'),
    { ...emptySlot, treeText: emptySlot.treeText.slice(0, 160) }
  );
  await synthDrag(page, `.tree-note[data-id="${emptyNoteId}"]`, '.tree-empty-slot[data-empty-dir="root/inbox/空拖目录"]', 'into');
  const droppedDir = await page.evaluate(
    async (id) => (await (await fetch('/api/notes/' + id)).json()).dir,
    emptyNoteId
  );
  check('笔记拖进空目录仍然生效', droppedDir === 'root/inbox/空拖目录', droppedDir);

  console.log('\n[10d] 目录多色（右键菜单内嵌色点 + 自定义 hex + 应用到子目录 + 清除）');
  {
    const colorBase = 'root/inbox/颜色测试';
    const colorChild = 'root/inbox/颜色测试/子目录';
    await page.evaluate(async (child) => {
      await fetch('/api/dirs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: child }) });
    }, colorChild);
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    const colorRow = `.tree-dir[data-dir="${colorBase}"]`;
    const childRow = `.tree-dir[data-dir="${colorChild}"]`;
    await page.click(colorRow, { button: 'right' });
    await page.waitForTimeout(200);
    const menuColor = await page.evaluate(() => ({
      swatches: document.querySelectorAll('#noteCtx [data-act="color"] [data-color]').length,
      hasCustom: !!document.querySelector('#noteCtx [data-act="color-custom"]'),
      hasSub: !!document.querySelector('#noteCtx [data-dir-color-sub]'),
      hasClear: !!document.querySelector('#noteCtx [data-act="color-clear"]'),
    }));
    check(
      '目录右键菜单含 10 个预设色点 / 自定义 / 应用到子目录 / 清除',
      menuColor.swatches === 10 && menuColor.hasCustom && menuColor.hasSub && menuColor.hasClear,
      menuColor
    );
    await page.click('#noteCtx [data-act="color"] [data-color="#C8A25A"]');
    await page.waitForTimeout(500);
    const pickedInfo = await page.evaluate(async (p) => {
      const tree = await (await fetch('/api/tree')).json();
      const find = (list) => {
        for (const n of list) {
          if (n.path === p) return n;
          const h = find(n.dirs);
          if (h) return h;
        }
        return null;
      };
      const node = find(tree.root.dirs);
      const row = document.querySelector(`.tree-dir[data-dir="${p}"]`);
      const cs = row ? getComputedStyle(row, '::before') : null;
      return {
        apiColor: node?.color || '',
        rowColor: row?.dataset.color || '',
        hasColor: !!row && row.classList.contains('has-color'),
        pressed: document.querySelector('#noteCtx [data-color="#C8A25A"]')?.getAttribute('aria-pressed'),
        menuOpen: !!document.querySelector('#noteCtx'),
        bar: cs ? (cs.content === 'none' ? 'none' : cs.width) : '',
      };
    }, colorBase);
    check(
      '点色点立即生效并持久化到后端，菜单保持打开、选中环显示、左侧出现 3px 色条',
      pickedInfo.apiColor === '#c8a25a' &&
        pickedInfo.rowColor === '#c8a25a' &&
        pickedInfo.hasColor &&
        pickedInfo.pressed === 'true' &&
        pickedInfo.menuOpen &&
        pickedInfo.bar === '3px',
      pickedInfo
    );
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    const persisted = await page.evaluate((p) => {
      const row = document.querySelector(`.tree-dir[data-dir="${p}"]`);
      return { color: row?.dataset.color || '', has: !!row && row.classList.contains('has-color') };
    }, colorBase);
    check('目录颜色刷新后仍然保留', persisted.color === '#c8a25a' && persisted.has, persisted);

    // 应用到子目录（勾选后选色带 recursive）
    await page.click(colorRow, { button: 'right' });
    await page.waitForTimeout(150);
    await page.locator('#noteCtx [data-dir-color-sub]').check();
    await page.click('#noteCtx [data-act="color"] [data-color="#6FA9A4"]');
    await page.waitForTimeout(500);
    const recInfo = await page.evaluate(async ({ base, child }) => {
      const tree = await (await fetch('/api/tree')).json();
      const find = (list, p) => {
        for (const n of list) {
          if (n.path === p) return n;
          const h = find(n.dirs, p);
          if (h) return h;
        }
        return null;
      };
      const bar = (sel) => {
        const row = document.querySelector(sel);
        if (!row) return '';
        const cs = getComputedStyle(row, '::before');
        return cs.content === 'none' ? 'none' : cs.width;
      };
      return {
        base: find(tree.root.dirs, base)?.color || '',
        child: find(tree.root.dirs, child)?.color || '',
        childRow: document.querySelector(`.tree-dir[data-dir="${child}"]`)?.dataset.color || '',
        baseBar: bar(`.tree-dir[data-dir="${base}"]`),
        childBar: bar(`.tree-dir[data-dir="${child}"]`),
      };
    }, { base: colorBase, child: colorChild });
    check(
      '勾选「应用到子目录」后同色覆盖整棵子树，父子行都有色条',
      recInfo.base === '#6fa9a4' && recInfo.child === '#6fa9a4' && recInfo.childRow === '#6fa9a4' && recInfo.baseBar === '3px' && recInfo.childBar === '3px',
      recInfo
    );

    // 自定义 hex：非法行内提示不生效
    await page.click('#noteCtx [data-act="color-custom"]');
    await page.waitForTimeout(150);
    await page.fill('#noteCtx [data-dir-color-hex]', '#12');
    await page.locator('#noteCtx [data-dir-color-hex]').press('Enter');
    await page.waitForTimeout(250);
    const badHex = await page.evaluate(() => ({
      err: document.querySelector('#noteCtx .ctx-hex-err')?.textContent || '',
      color: document.querySelector('.tree-dir[data-dir="root/inbox/颜色测试"]')?.dataset.color || '',
    }));
    check('自定义 hex 非法时给出行内提示且不生效', badHex.err.includes('#RGB') && badHex.color === '#6fa9a4', badHex);
    // 合法 #RGB 归一为小写 #rrggbb（复选仍勾选 → 也应用到子目录）
    await page.fill('#noteCtx [data-dir-color-hex]', '#ABC');
    await page.locator('#noteCtx [data-dir-color-hex]').press('Enter');
    await page.waitForTimeout(500);
    const goodHex = await page.evaluate(async ({ base, child }) => {
      const tree = await (await fetch('/api/tree')).json();
      const find = (list, p) => {
        for (const n of list) {
          if (n.path === p) return n;
          const h = find(n.dirs, p);
          if (h) return h;
        }
        return null;
      };
      return {
        base: find(tree.root.dirs, base)?.color || '',
        child: find(tree.root.dirs, child)?.color || '',
        row: document.querySelector(`.tree-dir[data-dir="${base}"]`)?.dataset.color || '',
      };
    }, { base: colorBase, child: colorChild });
    check(
      '自定义 hex 合法时生效并归一为 #rrggbb（带应用到子目录）',
      goodHex.base === '#aabbcc' && goodHex.child === '#aabbcc' && goodHex.row === '#aabbcc',
      goodHex
    );

    // 清除颜色（带 recursive）
    await page.click('#noteCtx [data-act="color-clear"]');
    await page.waitForTimeout(500);
    const cleared = await page.evaluate(async ({ base, child }) => {
      const tree = await (await fetch('/api/tree')).json();
      const find = (list, p) => {
        for (const n of list) {
          if (n.path === p) return n;
          const h = find(n.dirs, p);
          if (h) return h;
        }
        return null;
      };
      return {
        base: find(tree.root.dirs, base)?.color || '',
        child: find(tree.root.dirs, child)?.color || '',
        hasColor: !!document.querySelector(`.tree-dir[data-dir="${base}"]`)?.classList.contains('has-color'),
      };
    }, { base: colorBase, child: colorChild });
    check('清除颜色（带应用到子目录）清空父子颜色并移除色条', cleared.base === '' && cleared.child === '' && !cleared.hasColor, cleared);
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);

    // 重新打开菜单：应用到子目录默认不勾选；父设色（非递归）子目录不继承显示
    await page.click(colorRow, { button: 'right' });
    await page.waitForTimeout(150);
    const subUnchecked = await page.evaluate(() => document.querySelector('#noteCtx [data-dir-color-sub]')?.checked === false);
    check('重新打开目录菜单：应用到子目录默认不勾选（之前勾选不粘连）', subUnchecked);
    await page.click('#noteCtx [data-act="color"] [data-color="#C98A76"]');
    await page.waitForTimeout(500);
    const noInherit = await page.evaluate(async ({ base, child }) => {
      const tree = await (await fetch('/api/tree')).json();
      const find = (list, p) => {
        for (const n of list) {
          if (n.path === p) return n;
          const h = find(n.dirs, p);
          if (h) return h;
        }
        return null;
      };
      const childRow = document.querySelector(`.tree-dir[data-dir="${child}"]`);
      return {
        base: find(tree.root.dirs, base)?.color || '',
        child: find(tree.root.dirs, child)?.color || '',
        childHas: !!childRow && childRow.classList.contains('has-color'),
      };
    }, { base: colorBase, child: colorChild });
    check('子目录不继承父色显示（父设色后子目录仍无颜色）', noInherit.base === '#c98a76' && noInherit.child === '' && !noInherit.childHas, noInherit);

    // 普通目录可设色：染图标且画左侧色条（旧模型的「根目录」特例已随 hidden root 移除）
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    await page.click('.tree-dir[data-dir="root/inbox"]', { button: 'right' });
    await page.waitForTimeout(150);
    await page.click('#noteCtx [data-act="color"] [data-color="#7C8FC4"]');
    await page.waitForTimeout(500);
    const rootCol = await page.evaluate(async () => {
      const tree = await (await fetch('/api/tree')).json();
      const inbox = tree.root.dirs.find((r) => r.path === 'root/inbox');
      const row = document.querySelector('.tree-dir[data-dir="root/inbox"]');
      const cs = getComputedStyle(row, '::before');
      return {
        api: inbox?.color || '',
        row: row.dataset.color || '',
        root: row.classList.contains('is-root'),
        hasColor: row.classList.contains('has-color'),
        bar: cs.content === 'none' ? 'none' : cs.width,
      };
    });
    check(
      '普通目录设色：染图标并画左侧色条，无 is-root 标记',
      rootCol.api === '#7c8fc4' && rootCol.row === '#7c8fc4' && !rootCol.root && rootCol.hasColor && rootCol.bar === '3px',
      rootCol
    );

    // 重命名保留颜色
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    await page.click(colorRow, { button: 'right' });
    await page.waitForTimeout(150);
    await page.click('#noteCtx [data-act="rename"]');
    await page.waitForTimeout(200);
    await page.fill('[data-rename]', '颜色改名');
    await page.locator('[data-rename]').press('Enter');
    await waitUntil(async () => (await page.locator('.tree-dir[data-dir="root/inbox/颜色改名"]').count()) === 1);
    const renamedColor = await page.evaluate(() => document.querySelector('.tree-dir[data-dir="root/inbox/颜色改名"]')?.dataset.color || '');
    check('目录重命名后颜色保留', renamedColor === '#c98a76', renamedColor);

    // 移动后颜色跟随新路径
    await page.evaluate(async () => {
      await fetch('/api/dirs/move', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: 'root/inbox/颜色改名', parent: 'root/notes', index: 0 }) });
    });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    const movedColor = await page.evaluate(() => document.querySelector('.tree-dir[data-dir="root/notes/颜色改名"]')?.dataset.color || '');
    check('目录移动后颜色保留', movedColor === '#c98a76', movedColor);

    // 清理颜色测试数据
    await page.evaluate(async () => {
      await fetch('/api/dirs/root/inbox', { method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ color: '' }) });
      const enc = (p) => p.split('/').map(encodeURIComponent).join('/');
      await fetch('/api/dirs/' + enc('root/notes/颜色改名/子目录'), { method: 'DELETE' });
      await fetch('/api/dirs/' + enc('root/notes/颜色改名'), { method: 'DELETE' });
    });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(500);
  }

  console.log('\n[10e] 目录行点击=选中+开合 + caret 只开合 + 拖动阈值 / 抑制误触 / drop 后展开');
  {
    await resetAndOpen(page, noteId, '目录选中测试\n');
    const notesRow = '.tree-dir[data-dir="root/notes"]';
    const caretSel = `${notesRow} .caret`;
    const readDir = () =>
      page.evaluate(
        ({ caretSel }) => ({
          expanded: document.querySelector(caretSel)?.getAttribute('aria-expanded'),
          selected: document.querySelector('.tree-dir[data-dir="root/notes"]')?.getAttribute('aria-selected'),
        }),
        { caretSel }
      );
    if ((await readDir()).expanded === 'false') {
      await page.click(caretSel);
      await page.waitForTimeout(200);
    }
    const beforeSel = await readDir();
    // 需求 2（修复）：点目录行 = 选中 + 展开/收起切换
    await page.click(`${notesRow} .tname`);
    await page.waitForTimeout(250);
    const afterClick = await readDir();
    check(
      '需求 2：点击目录行 = 选中 + 收起（aria-selected=true 且 aria-expanded 反转）',
      beforeSel.expanded === 'true' && afterClick.expanded === 'false' && afterClick.selected === 'true',
      { beforeSel, afterClick }
    );
    await page.click(`${notesRow} .tname`);
    await page.waitForTimeout(250);
    const afterClick2 = await readDir();
    check(
      '需求 2：再点一次目录行重新展开（选中保持）',
      afterClick2.expanded === 'true' && afterClick2.selected === 'true',
      afterClick2
    );
    // caret 只开合，不改选中
    const otherRow = '.tree-dir[data-dir="root/inbox"]';
    await page.click(`${otherRow} .tname`);
    await page.waitForTimeout(250);
    const beforeCaret = await readDir();
    await page.click(caretSel);
    await page.waitForTimeout(250);
    const afterCaret = await readDir();
    check(
      'caret 只展开/折叠，不改变已选中的目录（选中仍在 inbox）',
      beforeCaret.selected === 'false' && afterCaret.expanded === 'false' && afterCaret.selected === 'false' &&
        (await page.evaluate(() => document.querySelector('.tree-dir[data-dir="root/inbox"]')?.getAttribute('aria-selected'))) === 'true',
      { beforeCaret, afterCaret }
    );
    await page.click(caretSel);
    await page.waitForTimeout(250);
    check('caret 再点一次重新展开', (await readDir()).expanded === 'true');
    // 展开状态持久化（刷新后仍是展开）
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    check('目录开合状态已持久化（刷新后仍展开）', (await readDir()).expanded === 'true', await readDir());
    if ((await readDir()).expanded === 'false') {
      await page.click(caretSel);
      await page.waitForTimeout(200);
    }

    // 真实鼠标 1px 微动点击目录行：仍按「点行」处理（选中 + 开合），不进入拖拽
    const inboxBox = await page.locator('.tree-dir[data-dir="root/inbox"]').boundingBox();
    const inboxExpandedBefore = await page.evaluate(
      () => document.querySelector('.tree-dir[data-dir="root/inbox"] .caret')?.getAttribute('aria-expanded')
    );
    await page.mouse.move(inboxBox.x + 60, inboxBox.y + inboxBox.height / 2);
    await page.mouse.down();
    await page.mouse.move(inboxBox.x + 61, inboxBox.y + inboxBox.height / 2, { steps: 1 });
    await page.mouse.up();
    await page.waitForTimeout(250);
    const micro = await page.evaluate(() => {
      const row = document.querySelector('.tree-dir[data-dir="root/inbox"]');
      return {
        expanded: row.querySelector('.caret')?.getAttribute('aria-expanded'),
        selected: row.getAttribute('aria-selected'),
        dragging: row.classList.contains('is-dragging'),
      };
    });
    check(
      '真实鼠标 1px 微动点击目录行：选中 + 开合（展开状态反转），不进入拖拽',
      micro.selected === 'true' && micro.expanded !== inboxExpandedBefore && micro.dragging === false,
      { inboxExpandedBefore, micro }
    );
    // 复原 inbox 展开态，避免影响后续断言
    await page.evaluate(() => {
      const row = document.querySelector('.tree-dir[data-dir="root/inbox"]');
      if (row.querySelector('.caret')?.getAttribute('aria-expanded') === 'false') row.querySelector('.caret').click();
    });
    await page.waitForTimeout(250);

    // 位移阈值：mousedown 后位移不足 2px 的程序化 dragstart 被取消（真正防误触靠 300ms 抑制）
    const thresh = await page.evaluate(() => {
      const row = document.querySelector('.tree-dir[data-dir="root/inbox/测试目录"]');
      const r = row.getBoundingClientRect();
      const x = r.left + 24;
      const y = r.top + r.height / 2;
      row.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 0, clientX: x, clientY: y }));
      const dt = new DataTransfer();
      const ev = new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: dt, clientX: x + 1, clientY: y });
      row.dispatchEvent(ev);
      window.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }));
      return { prevented: ev.defaultPrevented, dragging: row.classList.contains('is-dragging') };
    });
    check('拖动阈值：位移不足 2px 的程序化 dragstart 被取消（不进入拖动）', thresh.prevented === true && thresh.dragging === false, thresh);

    // dragstart → dragend 后 300ms 内的行 click / caret click 被抑制
    const suppress = await page.evaluate(() => {
      const row = document.querySelector('.tree-dir[data-dir="root/inbox/测试目录"]');
      const caret = row.querySelector('.caret');
      const beforeExpanded = caret.getAttribute('aria-expanded');
      const dt = new DataTransfer();
      row.dispatchEvent(new DragEvent('dragstart', { bubbles: true, cancelable: true, dataTransfer: dt }));
      row.dispatchEvent(new DragEvent('dragend', { bubbles: true, cancelable: true, dataTransfer: dt }));
      row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
      caret.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
      return { beforeExpanded, afterExpanded: caret.getAttribute('aria-expanded') };
    });
    check('拖拽结束后 300ms 内的行 click / caret click 被抑制（展开状态不变）', suppress.beforeExpanded === suppress.afterExpanded, suppress);

    // drop 进折叠目录后自动展开，内容立即可见
    const dropDir = 'root/inbox/折叠目标';
    const dropNote = await page.evaluate(async (d) => {
      await fetch('/api/dirs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: d }) });
      const r = await fetch('/api/notes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir: 'root/inbox', content: '折叠目标笔记\n', tags: [] }) });
      return (await r.json()).id;
    }, dropDir);
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    await page.click(`.tree-dir[data-dir="${dropDir}"] .caret`);
    await page.waitForTimeout(250);
    const collapsed0 = await page.evaluate((d) => document.querySelector(`.tree-dir[data-dir="${d}"] .caret`)?.getAttribute('aria-expanded'), dropDir);
    await synthDrag(page, `.tree-note[data-id="${dropNote}"]`, `.tree-dir[data-dir="${dropDir}"]`, 'into');
    await page.waitForTimeout(600);
    const dropState = await page.evaluate(({ d, id }) => ({
      expanded: document.querySelector(`.tree-dir[data-dir="${d}"] .caret`)?.getAttribute('aria-expanded'),
      openClass: document.querySelector(`.tree-dir[data-dir="${d}"]`)?.classList.contains('is-open'),
      inTree: !!document.querySelector(`.tree-note[data-id="${id}"]`),
    }), { d: dropDir, id: dropNote });
    check('drop 进折叠目录后自动展开，刚移入的笔记可见', collapsed0 === 'false' && dropState.expanded === 'true' && dropState.openClass && dropState.inTree, { collapsed0, dropState });

    // 真实鼠标拖拽（位移 > 阈值）：仍可同目录重排
    const realIds = await page.evaluate(async () => {
      const mk = async (c) =>
        (
          await (
            await fetch('/api/notes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir: 'root/inbox', content: c, tags: [] }) })
          ).json()
        ).id;
      return { a: await mk('真实拖甲\n'), b: await mk('真实拖乙\n') };
    });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    await page.click('#unfoldAllBtn');
    await page.waitForTimeout(250);
    const pa = await page.locator(`.tree-note[data-id="${realIds.a}"]`).boundingBox();
    const pb = await page.locator(`.tree-note[data-id="${realIds.b}"]`).boundingBox();
    await page.mouse.move(pa.x + pa.width / 2, pa.y + pa.height / 2);
    await page.mouse.down();
    await page.mouse.move(pa.x + pa.width / 2, pa.y + 4, { steps: 4 });
    await page.mouse.move(pb.x + pb.width / 2, pb.y + 3, { steps: 12 });
    await page.mouse.up();
    await page.waitForTimeout(800);
    const realOrder = await page.evaluate(async () => {
      const roots = (await (await fetch('/api/tree')).json()).root.dirs;
      return roots.find((r) => r.path === 'root/inbox').notes.map((n) => n.id);
    });
    check(
      '真实鼠标拖拽（位移超过阈值）仍可同目录重排',
      realOrder.indexOf(realIds.a) >= 0 && realOrder.indexOf(realIds.a) < realOrder.indexOf(realIds.b),
      { realOrder: realOrder.slice(0, 4), realIds }
    );
    // 清理本段数据
    await page.evaluate(async ({ realIds, dropDir, dropNote }) => {
      for (const id of [realIds.a, realIds.b, dropNote]) await fetch('/api/notes/' + id, { method: 'DELETE' });
      const enc = (p) => p.split('/').map(encodeURIComponent).join('/');
      await fetch('/api/dirs/' + enc(dropDir), { method: 'DELETE' });
    }, { realIds, dropDir, dropNote });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(500);
  }

  console.log('\n[11] 命令面板');
  await resetAndOpen(page, noteId, '# 搜索关键词ZZ\n\n正文\n');
  await page.keyboard.press('Escape');
  await page.keyboard.press('Control+k');
  await page.waitForTimeout(350);
  await page.keyboard.type('关键词ZZ');
  await page.waitForTimeout(600);
  const pal = await page.evaluate(() => ({
    open: document.querySelector('#palette').classList.contains('open'),
    items: [...document.querySelectorAll('.palette-item')].map((e) => e.innerText.replace(/\n/g, ' / ')),
    marks: [...document.querySelectorAll('.palette-item mark')].map((e) => e.textContent),
  }));
  check('搜索命中并高亮', pal.open && pal.items.some((x) => x.includes('搜索关键词ZZ')) && pal.marks.includes('关键词ZZ'), pal);
  await page.keyboard.press('Enter');
  await page.waitForTimeout(600);
  check('回车打开命中笔记', await page.evaluate(() => !document.querySelector('#editorWrap').hidden));

  console.log('\n[11a] 标签功能已移除（前端不再暴露标签云 / 标签编辑 / 搜索面板标签分组）');
  {
    const tagUi = await page.evaluate(() => {
      const placeholder = document.querySelector('#paletteInput')?.placeholder || '';
      return {
        tagCloud: !!document.querySelector('#tagCloud'),
        tagSect: !!document.querySelector('.tag-sect'),
        tagEditor: !!document.querySelector('#tagEditor'),
        tagInput: !!document.querySelector('#tagInput'),
        palettePlaceholder: placeholder,
        metaRow: !!document.querySelector('.meta-row'),
      };
    });
    check(
      '侧栏无标签云、编辑区无标签编辑器（.meta-row 仍在）',
      !tagUi.tagCloud && !tagUi.tagSect && !tagUi.tagEditor && !tagUi.tagInput && tagUi.metaRow,
      tagUi
    );
    check('命令面板 placeholder 不再提标签', tagUi.palettePlaceholder.includes('搜索标题与正文') && !tagUi.palettePlaceholder.includes('标签'), tagUi.palettePlaceholder);

    // 搜索仍正常：输入命中词后出现笔记分组，且没有「标签」分组
    await page.keyboard.press('Escape');
    await page.waitForTimeout(120);
    await page.keyboard.press('Control+k');
    await page.waitForTimeout(400);
    await page.locator('#paletteInput').click();
    await page.keyboard.type('关键词ZZ');
    await page.waitForTimeout(700);
    const palGroups = await page.evaluate(() => ({
      groups: [...document.querySelectorAll('.palette-group')].map((e) => e.textContent.trim()),
      items: [...document.querySelectorAll('.palette-item')].map((e) => e.innerText.replace(/\n/g, ' / ')),
    }));
    check(
      '搜索面板只有「笔记 / 命令」分组，无标签分组',
      palGroups.groups.length > 0 && !palGroups.groups.includes('标签') && palGroups.groups.includes('笔记') && palGroups.items.length > 0,
      palGroups
    );
    await page.keyboard.press('Escape');
    await page.waitForTimeout(200);

    // 旧笔记 front matter 的 tags 仍随保存原样回传（界面已无入口，但历史数据不能丢）
    await page.evaluate(async (id) => {
      await fetch('/api/notes/' + id, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: '# 搜索关键词ZZ\n\n正文\n', tags: ['旧标签'], title: '搜索关键词ZZ' }),
      });
    }, noteId);
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(600);
    await page.keyboard.press('Control+s');
    await page.waitForTimeout(1600);
    const keptAfterEdit = await page.evaluate(async (id) => {
      const n = await (await fetch('/api/notes/' + id)).json();
      return { tags: n.tags || [], tagEditor: !!document.querySelector('#tagEditor') };
    }, noteId);
    check(
      '旧笔记 front matter 的 tags 保存后仍然保留（界面已无入口）',
      keptAfterEdit.tags.includes('旧标签') && !keptAfterEdit.tagEditor,
      keptAfterEdit
    );
    // 收尾：把标签清掉，别影响后续用例
    await page.evaluate(async (id) => {
      await fetch('/api/notes/' + id, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ content: '# 搜索关键词ZZ\n\n正文\n', tags: [] }),
      });
    }, noteId);
    await page.waitForTimeout(150);

    // 老的 .ui.json 里残留的 tag 字段：读进来就丢，persistPrefs 不会再把它写回去
    await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: noteId, dir: 'root/inbox', tag: '旧标签' });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(500);
    await page.click('#foldAllBtn'); // 触发一次 persistPrefs（折叠状态变化）
    await page.waitForTimeout(400);
    const uiAfter = await page.evaluate(async () => (await (await fetch('/api/ui')).json()));
    check('老 .ui.json 的 tag 字段不再被写回（persistPrefs 已清理）', !('tag' in (uiAfter || {})), uiAfter);

    // 侧栏搜索框仍按 q 过滤目录树（不带 tag=）：先敲一个词再清空
    await page.fill('#railSearch', '关键词ZZ');
    await page.waitForTimeout(700);
    await page.fill('#railSearch', '');
    await page.waitForTimeout(700);

    // 网络层：启动 + 上面全部交互期间不该再请求 /api/tags，/api/tree 也不该带 tag= 参数
    const tagsReq = reqUrls.filter((u) => /\/api\/tags(\?|$)/.test(u));
    const treeWithTag = reqUrls.filter((u) => /\/api\/tree\?/.test(u) && /[?&]tag=/.test(u));
    const treeReq = reqUrls.filter((u) => /\/api\/tree(\?|$)/.test(u));
    const treeWithQ = treeReq.filter((u) => /[?&]q=/.test(u));
    check('网络层：全程不请求 /api/tags', tagsReq.length === 0, tagsReq.slice(0, 3));
    check(
      '网络层：/api/tree 请求不带 tag= 参数（且确实走过带 q= 的目录过滤）',
      treeWithTag.length === 0 && treeReq.length > 0 && treeWithQ.length > 0,
      { treeWithTag: treeWithTag.slice(0, 3), treeReq: treeReq.length, treeWithQ: treeWithQ.length }
    );
  }

  console.log('\n[11b] 失焦即保存 / 打印 / 笔记右键菜单');
  await resetAndOpen(page, noteId, '失焦前\n');
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('BLUR');
  await page.waitForTimeout(100);
  await page.click('.meta-row');
  await page.waitForTimeout(500);
  const blurSaved = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, noteId);
  check('光标离开编辑器即保存（不等切窗口/自动间隔）', blurSaved.includes('BLUR'), blurSaved);

  await resetAndOpen(page, noteId, '# 打印标题\n\n正文\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n');
  await page.evaluate(() => {
    window.print = () => {
      window.__printed = true;
    };
  });
  await page.click('#printBtn');
  await page.waitForTimeout(300);
  const printInfo = await page.evaluate(() => ({
    printed: window.__printed,
    h1: document.querySelector('#printDoc h1')?.textContent,
    table: !!document.querySelector('#printDoc table'),
    th: [...document.querySelectorAll('#printDoc th')].map((e) => e.textContent),
  }));
  check(
    '打印按钮生成含标题与表格的打印文档并调用 window.print',
    printInfo.printed && printInfo.h1 === '打印标题' && printInfo.table && printInfo.th.join(',') === 'A,B',
    printInfo
  );

  const ctxNote = await page.evaluate(async () => {
    const r = await fetch('/api/notes', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ dir: 'root/inbox', content: '右键原笔记\n\n正文\n', tags: [] }),
    });
    return r.json();
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(500);
  await page.click(`.tree-note[data-id="${ctxNote.id}"]`, { button: 'right' });
  await page.waitForTimeout(250);
  const ctxMenu = await page.evaluate(() => ({
    show: !!document.querySelector('#noteCtx'),
    acts: [...document.querySelectorAll('#noteCtx .ctx-item')].map((e) => e.dataset.act),
  }));
  check('右键笔记出现复制 / 删除菜单', ctxMenu.show && ctxMenu.acts.join(',') === 'copy,delete', ctxMenu);
  await page.click('#noteCtx [data-act="copy"]');
  await page.waitForTimeout(700);
  const copied = await page.evaluate(async (srcId) => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const inbox = roots.find((r) => r.path === 'root/inbox');
    const hit = inbox.notes.find((n) => n.id !== srcId && n.title.startsWith('右键原笔记') && n.title.endsWith('- 复制'));
    if (!hit) return null;
    const body = await (await fetch('/api/notes/' + hit.id)).json();
    return { id: hit.id, dir: hit.dir, title: hit.title, content: body.content };
  }, ctxNote.id);
  check(
    '复制：同目录生成标题带“- 复制”后缀的笔记',
    !!copied && copied.dir === 'root/inbox' && copied.title === '右键原笔记 - 复制' && copied.content.startsWith('右键原笔记 - 复制\n\n正文'),
    copied
  );
  if (copied) {
    await page.click(`.tree-note[data-id="${copied.id}"]`, { button: 'right' });
    await page.waitForTimeout(200);
    await page.click('#noteCtx [data-act="delete"]');
    // 删除后要先等目录树重绘（实测 400~1400ms），再断言「树里没了 / 已在回收站」
    await waitUntil(async () => (await page.locator(`.tree-note[data-id="${copied.id}"]`).count()) === 0);
    const del = await page.evaluate(async (cid) => ({
      confirmOpen: document.querySelector('#confirm').classList.contains('open'),
      inTrash: (await (await fetch('/api/trash')).json()).items.some((t) => t.id === cid),
      inTree: !!document.querySelector(`.tree-note[data-id="${cid}"]`),
      ctxOpen: !!document.querySelector('#noteCtx'),
    }), copied.id);
    check('删除：不弹确认框直接进回收站', !del.confirmOpen && del.inTrash && !del.inTree && !del.ctxOpen, del);
  }
  await page.evaluate(async (id) => fetch('/api/notes/' + id, { method: 'DELETE' }), ctxNote.id);
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(400);

  console.log('\n[11c] 搜索面板：分栏预览 + 关键词高亮 + 短查询片段 + XSS 安全');
  {
    const seed = await page.evaluate(async () => {
      const mk = async (content, title) =>
        (
          await (
            await fetch('/api/notes', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ dir: 'root/notes', content, tags: [], title }) })
          ).json()
        ).id;
      const a = await mk('部署流程梳理\n\n上线前确认部署清单，部署完成后观察日志。\n', '部署流程梳理');
      const b = await mk('会议纪要\n\n这次会议决定：部署窗口改到周三，部署负责人轮值。\n', '会议纪要');
      const x = await mk('部署XSS测试 <img src=x onerror="window.__xss=1"> 以及 <b>粗体</b>\n', '部署XSS测试');
      const d = await mk('含 amp 字样 alpha\n', 'A & B <tag> 对比');
      return { a, b, x, d };
    });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(500);
    await page.keyboard.press('Control+k');
    await page.waitForTimeout(350);
    const split0 = await page.evaluate(() => {
      const pal = document.querySelector('#palette.open .palette');
      const left = document.querySelector('.palette-left');
      const prev = document.querySelector('.palette-preview');
      const rect = pal?.getBoundingClientRect();
      return {
        open: !!document.querySelector('#palette.open'),
        previewVisible: !!prev && prev.getBoundingClientRect().width > 50 && getComputedStyle(prev).display !== 'none',
        leftW: left ? Math.round(left.getBoundingClientRect().width) : 0,
        palW: rect ? Math.round(rect.width) : 0,
      };
    });
    check('搜索面板为分栏（左列表 + 右预览）', split0.open && split0.previewVisible && split0.leftW >= 280 && split0.palW >= 600, split0);
    await waitUntil(
      async () =>
        await page.evaluate(() => {
          const t = document.querySelector('#previewTitle')?.innerText || '';
          const b = document.querySelector('#previewBody')?.innerText || '';
          return t.length > 0 && b.length > 0;
        }),
      4000
    );
    const rec0 = await page.evaluate(() => ({
      title: document.querySelector('#previewTitle')?.innerText || '',
      counts: document.querySelectorAll('.palette-item[data-type="note"]').length,
      hasNewDir: [...document.querySelectorAll('.palette-item')].some((e) => e.innerText.includes('新建目录')),
      hasNewNote: [...document.querySelectorAll('.palette-item')].some((e) => e.innerText.includes('新建笔记')),
    }));
    check('空查询：最近 6 篇 + 原有命令，并默认预览第一篇', rec0.counts > 0 && rec0.counts <= 6 && rec0.hasNewDir && rec0.hasNewNote && rec0.title.length > 0, rec0);

    await page.locator('#paletteInput').click();
    await page.keyboard.type('部署');
    await page.waitForTimeout(750);
    const shortRes = await page.evaluate(() => {
      const items = [...document.querySelectorAll('.palette-item[data-type="note"]')];
      const snips = items.map((e) => e.querySelector('.palette-item__snip')?.innerHTML || '');
      return {
        count: items.length,
        meta: document.querySelector('#paletteMeta')?.innerText.replace(/\s+/g, ' ') || '',
        marks: [...document.querySelectorAll('.palette-item mark')].map((m) => m.textContent),
        snipHasMark: snips.some((h) => h.includes('<mark>部署</mark>')),
        snipText: items.map((e) => e.querySelector('.palette-item__snip')?.innerText || '').join(' | ').slice(0, 160),
      };
    });
    check(
      '2 字短查询有结果，列表片段出现 <mark> 高亮与计数',
      shortRes.count >= 3 && shortRes.marks.includes('部署') && shortRes.snipHasMark && shortRes.meta.includes('找到') && shortRes.meta.includes('显示前'),
      shortRes
    );
    await waitUntil(async () => await page.evaluate(() => document.querySelectorAll('#previewBody mark.search-hl').length > 0), 4000);
    const prevShort = await page.evaluate(() => ({
      title: document.querySelector('#previewTitle')?.innerText || '',
      bodyMarks: document.querySelectorAll('#previewBody mark.search-hl').length,
      hits: document.querySelector('#previewHits')?.innerText || '',
    }));
    check('预览加载正文并高亮关键词，显示正文命中次数', prevShort.title.length > 0 && prevShort.bodyMarks > 0 && /正文命中 [1-9]\d* 处/.test(prevShort.hits), prevShort);

    const title0 = await page.evaluate(() => document.querySelector('#previewTitle')?.innerText || '');
    await page.locator('#paletteInput').press('ArrowDown');
    await page.waitForTimeout(600);
    const afterDown = await page.evaluate(() => ({
      title: document.querySelector('#previewTitle')?.innerText || '',
      active: document.querySelector('.palette-item[data-active="true"]')?.getAttribute('data-note-id') || '',
    }));
    check('↑↓ 切换选中项时右侧预览标题随之变化', afterDown.title !== title0 && afterDown.active.length > 0, { title0, afterDown });

    // 3 字以上长查询（FTS）
    await page.locator('#paletteInput').press('Control+a');
    await page.keyboard.type('部署流程梳理');
    await page.waitForTimeout(750);
    const longRes = await page.evaluate(() => ({
      count: document.querySelectorAll('.palette-item[data-type="note"]').length,
      marks: [...document.querySelectorAll('.palette-item mark')].map((m) => m.textContent),
    }));
    check('3 字以上长查询（FTS）同样返回结果并高亮', longRes.count >= 1 && longRes.marks.some((m) => m.includes('部署流程梳理')), longRes);

    // 标题含 HTML 特殊字符：高亮按原文计算，不拆 HTML 实体
    await page.locator('#paletteInput').press('Control+a');
    await page.keyboard.type('amp');
    await page.waitForTimeout(750);
    const entityAmp = await page.evaluate(() => {
      const items = [...document.querySelectorAll('.palette-item[data-type="note"]')];
      const hit = items.find((e) => (e.querySelector('.palette-item__t')?.innerText || '').includes('对比'));
      const t = hit ? hit.querySelector('.palette-item__t') : null;
      return { found: !!hit, html: t ? t.innerHTML : '', text: t ? t.innerText : '' };
    });
    check(
      '标题含 &/< 时按 amp 搜索不拆 HTML 实体（不把 &amp; 里的 amp 当命中）',
      entityAmp.found && entityAmp.html.includes('&amp;') && entityAmp.html.includes('&lt;tag&gt;') && !entityAmp.html.includes('<mark>'),
      entityAmp
    );
    await page.locator('#paletteInput').press('Control+a');
    await page.keyboard.type('a');
    await page.waitForTimeout(750);
    const entityA = await page.evaluate(() => {
      const items = [...document.querySelectorAll('.palette-item[data-type="note"]')];
      const hit = items.find((e) => (e.querySelector('.palette-item__t')?.innerText || '').includes('对比'));
      const t = hit ? hit.querySelector('.palette-item__t') : null;
      return {
        found: !!hit,
        html: t ? t.innerHTML : '',
        marks: t ? [...t.querySelectorAll('mark')].map((m) => m.textContent) : [],
      };
    });
    check(
      '标题含 & 搜索 a：只高亮原文命中，不把 &amp; 拆成 &<mark>a</mark>mp;',
      entityA.found &&
        entityA.html.includes('&amp;') &&
        entityA.html.includes('&lt;t') &&
        entityA.html.includes('g&gt;') &&
        !entityA.html.includes('&<mark>') &&
        entityA.marks.some((m) => m.toLowerCase() === 'a'),
      entityA
    );

    // XSS 安全：正文含 <img onerror> 不执行、不产生 img 标签，且仍安全高亮
    await page.locator('#paletteInput').press('Control+a');
    await page.keyboard.type('部署XSS测试');
    await page.waitForTimeout(750);
    await waitUntil(
      async () =>
        await page.evaluate(() => (document.querySelector('#previewBody')?.innerText || '').includes('XSS')),
      4000
    );
    const xssRes = await page.evaluate(() => {
      const body = document.querySelector('#previewBody');
      return {
        count: document.querySelectorAll('.palette-item[data-type="note"]').length,
        imgs: document.querySelectorAll('#previewBody img').length,
        xss: window.__xss || 0,
        html: body ? body.innerHTML : '',
        bodyMarks: document.querySelectorAll('#previewBody mark.search-hl').length,
        text: body ? body.innerText.slice(0, 120) : '',
      };
    });
    check(
      'XSS 安全：正文 <img onerror> 被转义为文本、不执行、不产生 img 标签',
      xssRes.count >= 1 && xssRes.imgs === 0 && xssRes.xss === 0 && !xssRes.html.includes('<img') && xssRes.html.includes('&lt;img') && xssRes.bodyMarks > 0,
      { ...xssRes, html: xssRes.html.slice(0, 160) }
    );

    // Enter 打开当前选中笔记
    await page.keyboard.press('Enter');
    await page.waitForTimeout(700);
    const opened = await page.evaluate(() => ({
      title: document.querySelector('#noteTitle')?.value || '',
      text: document.querySelector('#edVditor .vditor-ir pre.vditor-reset')?.innerText || '',
      hidden: document.querySelector('#editorWrap')?.hidden,
    }));
    check('回车打开当前选中的命中笔记', !opened.hidden && (opened.title.includes('部署XSS测试') || opened.text.includes('部署XSS测试')), opened);

    // 重新打开：查询清空、回到空态
    await page.keyboard.press('Control+k');
    await page.waitForTimeout(350);
    const reopen = await page.evaluate(() => ({
      q: document.querySelector('#paletteInput')?.value,
      open: !!document.querySelector('#palette.open'),
      cmds: [...document.querySelectorAll('.palette-item')].some((e) => e.innerText.includes('新建笔记')),
    }));
    check('重新打开搜索面板：查询清空、回到空态最近笔记与命令', reopen.open && reopen.q === '' && reopen.cmds, reopen);

    // 无命中：清空预览并显示空态占位（不残留上一篇正文）
    await page.locator('#paletteInput').click();
    await page.keyboard.type('完全不存在zzz');
    await page.waitForTimeout(700);
    const noHit = await page.evaluate(() => ({
      notes: document.querySelectorAll('.palette-item[data-type="note"]').length,
      hasTitle: !!document.querySelector('#previewTitle'),
      hasBody: !!document.querySelector('#previewBody'),
      emptyText: document.querySelector('.palette-preview .pv-empty')?.textContent || '',
    }));
    check(
      '查询无命中时清空预览并显示空态占位（不残留上一篇正文）',
      noHit.notes === 0 && !noHit.hasTitle && !noHit.hasBody && noHit.emptyText.length > 0,
      noHit
    );

    // 防抖窗口内立即回车：打开新查询命中首项，而不是旧列表 / 空态首项
    await page.locator('#paletteInput').press('Control+a');
    await page.keyboard.type('会议纪要');
    await page.keyboard.press('Enter');
    await page.waitForTimeout(700);
    const quickEnter = await page.evaluate(() => ({
      paletteOpen: !!document.querySelector('#palette.open'),
      title: document.querySelector('#noteTitle')?.value || '',
      text: document.querySelector('#edVditor .vditor-ir pre.vditor-reset')?.innerText || '',
    }));
    check(
      '防抖窗口内按 Enter 打开的是新查询命中首项（非旧列表首项）',
      !quickEnter.paletteOpen && (quickEnter.title.includes('会议纪要') || quickEnter.text.includes('会议纪要')),
      quickEnter
    );

    // 重新打开面板供窄屏检查
    await page.keyboard.press('Control+k');
    await page.waitForTimeout(350);

    // 窄屏退化单栏、隐藏预览、无横向溢出
    await page.setViewportSize({ width: 390, height: 780 });
    await page.waitForTimeout(350);
    const mobPal = await page.evaluate(() => {
      const prev = document.querySelector('.palette-preview');
      const pal = document.querySelector('#palette .palette');
      return {
        open: !!document.querySelector('#palette.open'),
        prevHidden: !prev || getComputedStyle(prev).display === 'none' || prev.getBoundingClientRect().width === 0,
        overflow: document.documentElement.scrollWidth > window.innerWidth + 1,
        palW: Math.round(pal?.getBoundingClientRect().width || 0),
      };
    });
    check('窄屏（≤880px）搜索面板退化单栏：隐藏右侧预览、无横向溢出', mobPal.open && mobPal.prevHidden && !mobPal.overflow && mobPal.palW <= 390, mobPal);
    await page.keyboard.press('Escape');
    await page.waitForTimeout(150);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.waitForTimeout(300);

    await page.evaluate(async (seed) => {
      for (const id of Object.values(seed)) await fetch('/api/notes/' + id, { method: 'DELETE' });
    }, seed);
    // 下一段 [12] 开头会 resetAndOpen 换回主测试笔记，这里不必先 reload（当前打开的种子笔记刚被删，直接刷会 404）
  }

  console.log('\n[12] 离开页面时落盘');
  await resetAndOpen(page, noteId, '离开前\n');
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('LEAVE');
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(600);
  const leaveSaved = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, noteId);
  check('未等防抖直接刷新，内容已落盘', leaveSaved.includes('LEAVE'), leaveSaved);

  // 大笔记（JSON 请求体 > 64KiB）：keepalive 请求会被浏览器按 Fetch 规范的配额直接拒掉，
  // 所以 api 层会退回普通请求，flushOnLeave 还会先写一份 localStorage 兜底日志；
  // 重新加载后 boot() → recoverPendingLocal() 把没落盘的那份补写回去。
  console.log('\n[12b] 大笔记（请求体 > 64KiB）离开页面时落盘');
  const bigBase = '大笔记基线\n\n' + '长'.repeat(22000) + '\n'; // 约 66KB（UTF-8 每字 3 字节）
  await resetAndOpen(page, noteId, bigBase);
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('BIGLEAVE');
  await page.reload({ waitUntil: 'networkidle' });
  // 落盘可能是「卸载时的普通请求」或「重新加载后的兜底补写」，给一小段轮询时间
  let bigSaved = '';
  for (let i = 0; i < 40; i++) {
    bigSaved = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, noteId);
    if (bigSaved.includes('BIGLEAVE')) break;
    await page.waitForTimeout(200);
  }
  check('大笔记（请求体 > 64KiB）未等防抖直接刷新，内容也已落盘', bigSaved.includes('BIGLEAVE'), {
    len: bigSaved.length,
    tail: bigSaved.slice(-40),
  });

  // 草稿是 POST（不幂等）：卸载时 beforeunload/pagehide 会连着触发两次 flushOnLeave，
  // 若两次都发请求、或新页启动时兜底补写又建一次，就会在服务端多出 2~3 篇一样的笔记。
  // 这里断言「草稿 + 不等防抖直接刷新」最终只落盘 1 篇，且内容完整。
  console.log('\n[12c] 草稿：输入后不等防抖直接刷新，只落盘 1 篇（不重复建档）');
  const draftsWithMark = async (mark) =>
    page.evaluate(async (mk) => {
      const roots = (await (await fetch('/api/tree')).json()).root.dirs;
      const metas = [];
      const walk = (ns) =>
        ns.forEach((n) => {
          n.notes.forEach((m) => metas.push(m));
          walk(n.dirs);
        });
      walk(roots);
      const hits = metas.filter((m) => (m.title || '').includes(mk));
      const bodies = [];
      for (const h of hits) bodies.push((await (await fetch('/api/notes/' + h.id)).json()).content);
      return { count: hits.length, bodies };
    }, mark);

  await page.click('#newBtn');
  await page.waitForTimeout(300);
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.type('DRAFTONCE');
  await page.reload({ waitUntil: 'networkidle' });
  // 落盘可能由「卸载时的请求」或「新页 boot 的兜底补写」完成，先轮询到至少 1 篇
  let draftInfo = { count: 0, bodies: [] };
  for (let i = 0; i < 40; i++) {
    draftInfo = await draftsWithMark('DRAFTONCE');
    if (draftInfo.count >= 1) break;
    await page.waitForTimeout(200);
  }
  // 再多等一会儿，确认没有"迟到的第二篇"
  await page.waitForTimeout(1200);
  draftInfo = await draftsWithMark('DRAFTONCE');
  check(
    '草稿：输入后不等防抖直接刷新，只落盘 1 篇且内容完整',
    draftInfo.count === 1 && String(draftInfo.bodies[0] || '').includes('DRAFTONCE'),
    draftInfo
  );
  // 清理：把这次产生的草稿笔记删掉，免得影响后面的用例
  await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).root.dirs;
    const ids = [];
    const walk = (ns) =>
      ns.forEach((n) => {
        n.notes.forEach((m) => {
          if ((m.title || '').includes('DRAFTONCE')) ids.push(m.id);
        });
        walk(n.dirs);
      });
    walk(roots);
    for (const id of ids) await fetch('/api/notes/' + id, { method: 'DELETE' });
  });

  console.log('\n[13] 导出 Markdown / PDF');
  const expMd = '# 项目复盘 · 2026\n\n正文第一段\n\n- 列表项\n';
  await resetAndOpen(page, noteId, expMd);
  // 先让编辑器内容落盘：导出取的是编辑器最新值，应与落盘内容逐字一致
  await page.keyboard.press('Control+s');
  await page.waitForTimeout(1600);
  const expBtn = await page.evaluate(() => {
    const b = document.querySelector('#exportBtn');
    if (!b) return null;
    const box = b.closest('#noteActions');
    return {
      inNoteActions: !!box,
      isFirst: !!box && box.firstElementChild === b,
      title: b.getAttribute('title'),
      aria: b.getAttribute('aria-label'),
      haspopup: b.getAttribute('aria-haspopup'),
      expanded: b.getAttribute('aria-expanded'),
      icon: b.querySelector('use')?.getAttribute('href'),
      open: b.classList.contains('is-open'),
    };
  });
  check(
    '导出按钮：在 #noteActions 首位，title/aria-label 为「导出」，图标 #i-download，默认收起',
    !!expBtn &&
      expBtn.inNoteActions &&
      expBtn.isFirst &&
      expBtn.title === '导出' &&
      expBtn.aria === '导出' &&
      expBtn.haspopup === 'menu' &&
      expBtn.expanded === 'false' &&
      !expBtn.open &&
      expBtn.icon === '#i-download',
    expBtn
  );

  await page.click('#exportBtn');
  await page.waitForTimeout(250);
  const expMenu = await page.evaluate(() => {
    const m = document.querySelector('#exportMenu');
    const b = document.querySelector('#exportBtn');
    if (!m) return { missing: true };
    const r = m.getBoundingClientRect();
    return {
      role: m.getAttribute('role'),
      items: [...m.querySelectorAll('[data-export]')].map((e) => e.dataset.export),
      head: (m.querySelector('.exp-head')?.innerText || '').replace(/\s+/g, ' ').trim(),
      foot: (m.querySelector('.exp-foot')?.innerText || '').replace(/\s+/g, ' ').trim(),
      pdfSub: (m.querySelector('[data-export="pdf"] .exp-txt span')?.textContent || '').trim(),
      expanded: b.getAttribute('aria-expanded'),
      open: b.classList.contains('is-open'),
      width: Math.round(r.width),
      inView: r.left >= 0 && r.top >= 0 && r.right <= window.innerWidth + 1 && r.bottom <= window.innerHeight + 1,
    };
  });
  check(
    '导出菜单：role=menu，含 md / pdf 两项，头部显示笔记标题，视口内',
    !expMenu.missing &&
      expMenu.role === 'menu' &&
      expMenu.items.join(',') === 'md,pdf' &&
      expMenu.head.includes('项目复盘 · 2026') &&
      expMenu.head.includes('导出当前笔记') &&
      expMenu.expanded === 'true' &&
      expMenu.open &&
      expMenu.width > 200 &&
      expMenu.width <= 244 &&
      expMenu.inView,
    expMenu
  );
  check(
    '导出菜单：PDF 项副标题说明后台生成，底部说明「后台生成 + 文件名用笔记标题」',
    /后台生成/.test(expMenu.pdfSub || '') && /后台生成/.test(expMenu.foot || '') && /文件名用笔记标题/.test(expMenu.foot || ''),
    { pdfSub: expMenu.pdfSub, foot: expMenu.foot }
  );

  await page.keyboard.press('Escape');
  await page.waitForTimeout(250);
  check(
    '导出菜单：Esc 关闭',
    await page.evaluate(() => !document.querySelector('#exportMenu') && document.querySelector('#exportBtn').getAttribute('aria-expanded') === 'false')
  );

  await page.click('#exportBtn');
  await page.waitForTimeout(200);
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.waitForTimeout(300);
  check(
    '导出菜单：点外部（编辑区）关闭',
    await page.evaluate(() => !document.querySelector('#exportMenu') && document.querySelector('#exportBtn').getAttribute('aria-expanded') === 'false')
  );

  // MD 导出：文件名 = 标题.md，内容 === 已保存的 Markdown 原文
  const mdSaved = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, noteId);
  await page.click('#exportBtn');
  await page.waitForTimeout(200);
  const [mdDownload] = await Promise.all([
    page.waitForEvent('download'),
    page.click('#exportMenu [data-export="md"]'),
  ]);
  const mdName = mdDownload.suggestedFilename();
  const mdToast = await page.evaluate(() => (document.querySelector('#toast')?.innerText || '').replace(/\s+/g, ' '));
  const mdBody = fs.readFileSync(await mdDownload.path(), 'utf8');
  check('导出 MD：文件名 === 笔记标题.md', mdName === '项目复盘 · 2026.md', mdName);
  check('导出 MD：内容 === 笔记 Markdown 原文', mdBody === mdSaved, { mdBody, mdSaved });
  check('导出 MD：toast 提示已导出', mdToast.includes('已导出') && mdToast.includes('项目复盘 · 2026.md'), mdToast);
  check('导出 MD：菜单已关闭', await page.evaluate(() => !document.querySelector('#exportMenu')));

  // PDF 导出：由后台生成（POST /api/export/pdf），前端拿 Blob 直接下载，不走 window.print
  await page.evaluate(() => {
    window.__printCalls = 0;
    window.print = () => {
      window.__printCalls = (window.__printCalls || 0) + 1;
    };
  });
  const titleBefore = await page.evaluate(() => document.title);
  await page.click('#exportBtn');
  await page.waitForTimeout(200);
  const [pdfDownload] = await Promise.all([
    page.waitForEvent('download'),
    page.click('#exportMenu [data-export="pdf"]'),
  ]);
  const pdfName = pdfDownload.suggestedFilename();
  const pdfBytes = fs.readFileSync(await pdfDownload.path());
  const pdfHead = pdfBytes.subarray(0, 5).toString('latin1');
  await page.waitForTimeout(400);
  const pdfInfo = await page.evaluate(() => ({
    calls: window.__printCalls,
    title: document.title,
    printDocText: document.querySelector('#printDoc')?.textContent || '',
    toast: (document.querySelector('#toast')?.innerText || '').replace(/\s+/g, ' '),
    menuOpen: !!document.querySelector('#exportMenu'),
    expanded: document.querySelector('#exportBtn').getAttribute('aria-expanded'),
  }));
  check('导出 PDF：文件名 === 笔记标题.pdf', pdfName === '项目复盘 · 2026.pdf', pdfName);
  check(
    '导出 PDF：下载到真实 PDF 文件（%PDF- 开头，体积 > 1KB）',
    pdfHead === '%PDF-' && pdfBytes.length > 1024,
    { pdfHead, size: pdfBytes.length }
  );
  check('导出 PDF：不触发 window.print', pdfInfo.calls === 0, pdfInfo.calls);
  check('导出 PDF：document.title 不变', pdfInfo.title === titleBefore, { title: pdfInfo.title, titleBefore });
  check(
    '导出 PDF：不渲染打印视图，toast 提示已导出，菜单已关闭',
    pdfInfo.printDocText.trim() === '' &&
      pdfInfo.toast.includes('已导出') &&
      pdfInfo.toast.includes('项目复盘 · 2026.pdf') &&
      !pdfInfo.menuOpen &&
      pdfInfo.expanded === 'false',
    pdfInfo
  );

  // 文件名清洗：标题含 : / ? 等非法字符
  const badNoteId = await page.evaluate(async () => {
    const r = await fetch('/api/notes', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ dir: 'root/inbox', content: '# 非法: 标题/测试? 计划\n\n正文\n', tags: [] }),
    });
    return (await r.json()).id;
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(500);
  await page.click(`.tree-note[data-id="${badNoteId}"]`);
  await page.waitForTimeout(600);
  await page.click('#exportBtn');
  await page.waitForTimeout(200);
  const badHead = await page.evaluate(() => (document.querySelector('#exportMenu .exp-head b')?.textContent || '').trim());
  const [badDownload] = await Promise.all([
    page.waitForEvent('download'),
    page.click('#exportMenu [data-export="md"]'),
  ]);
  const badName = badDownload.suggestedFilename();
  check(
    '导出 MD：文件名清洗掉 \\ / : * ? " < > | 等非法字符',
    !/[\\/:*?"<>|]/.test(badName) && badName.endsWith('.md') && badName === badHead + '.md',
    { badName, badHead }
  );
  await page.click('#exportBtn');
  await page.waitForTimeout(200);
  const [badPdfDownload] = await Promise.all([
    page.waitForEvent('download'),
    page.click('#exportMenu [data-export="pdf"]'),
  ]);
  const badPdfName = badPdfDownload.suggestedFilename();
  check(
    '导出 PDF：文件名同样清洗成合法字符，与标题一致',
    badPdfName === badHead + '.pdf' && !/[\\/:*?"<>|]/.test(badPdfName),
    { badPdfName, badHead }
  );
  await page.evaluate(async (id) => fetch('/api/notes/' + id, { method: 'DELETE' }), badNoteId);
  // 把会话偏好指回原来那篇：否则启动时会去打开已删的笔记，报 404
  await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: noteId, dir: 'root/inbox', tag: null });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(400);

  // 390px 窄屏：菜单靠右对齐且不溢出视口
  await page.setViewportSize({ width: 390, height: 780 });
  await page.waitForTimeout(300);
  await page.click('#exportBtn');
  await page.waitForTimeout(250);
  const narrow = await page.evaluate(() => {
    const m = document.querySelector('#exportMenu');
    if (!m) return { missing: true };
    const r = m.getBoundingClientRect();
    return {
      left: Math.round(r.left),
      right: Math.round(r.right),
      w: Math.round(r.width),
      inView: r.left >= 0 && r.right <= window.innerWidth + 1 && r.top >= 0 && r.bottom <= window.innerHeight + 1,
    };
  });
  check('390px 窄屏：导出菜单靠右且不超出视口', !narrow.missing && narrow.inView && narrow.right <= 390, narrow);
  await page.keyboard.press('Escape');
  await page.waitForTimeout(200);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.waitForTimeout(300);

  // 无笔记（回收站视图）时导出入口隐藏
  await page.click('#setBtn');
  await page.waitForTimeout(200);
  await page.click('#setTrash');
  await page.waitForTimeout(600);
  check(
    '回收站视图下导出按钮隐藏',
    await page.evaluate(() => {
      const b = document.querySelector('#exportBtn');
      if (!b) return true;
      return b.offsetParent === null;
    })
  );
  await page.click('#trashBack');
  await page.waitForTimeout(300);

  console.log('\n[13b] 标题栏（方案 C 元信息行内标题）+ 网页标题 + 任务列表渲染 + 目录右键重命名/删除');
  await resetAndOpen(page, noteId, BASE_MD);
  const titleState = await page.evaluate(() => ({
    hasInput: !!document.querySelector('.meta-row #noteTitle'),
    value: document.querySelector('#noteTitle')?.value || '',
    placeholder: document.querySelector('#noteTitle')?.placeholder || '',
    docTitle: document.title,
  }));
  check(
    '标题栏：元信息行内输入框，旧笔记按正文首行派生标题，网页标题显示「标题 · 泽波笔记」',
    titleState.hasInput && titleState.value === '第一段文字' && titleState.docTitle === '第一段文字 · 泽波笔记',
    titleState
  );
  await page.fill('#noteTitle', '自定义标题');
  const liveDocTitle = await page.title();
  check('标题栏：输入即时更新网页标题', liveDocTitle === '自定义标题 · 泽波笔记', liveDocTitle);
  await page.locator('#noteTitle').press('Enter');
  await page.waitForTimeout(900);
  const savedTitle = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).title, noteId);
  check('标题栏：失焦保存写回独立标题', savedTitle === '自定义标题', savedTitle);

  // 任务列表：直接点工具条上的任务列表按钮（分段紧凑三件套）→ 编辑器渲染 checkbox，落盘为 - [ ]
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 0, 0);
  await page.click('.tb[data-md="task"]');
  await page.waitForTimeout(350);
  const taskRendered = await page.evaluate(() => !!document.querySelector('#edVditor li.vditor-task input[type="checkbox"]'));
  const taskSaved = await saveAndGet(page, noteId);
  check('任务列表：编辑器渲染 checkbox 且 Markdown 落盘为 - [ ]', taskRendered && taskSaved === '- [ ]  第一段文字\n\n第二段文字\n', { taskRendered, taskSaved });

  // 目录右键菜单：重命名（就地输入）/ 根目录置灰 / 空目录删除二次确认
  const e2eDir = 'root/inbox/e2e重命名目录';
  await page.evaluate(async (p) => {
    await fetch('/api/dirs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: p }) });
  }, e2eDir);
  await resetAndOpen(page, noteId, BASE_MD);
  const dirRowSel = `.tree-dir[data-dir="${e2eDir}"]`;
  await page.click(dirRowSel, { button: 'right' });
  await page.waitForTimeout(200);
  const dirMenu = await page.evaluate(() => ({
    kind: document.querySelector('#noteCtx')?.dataset.kind,
    acts: [...document.querySelectorAll('#noteCtx .ctx-item')].map((b) => b.dataset.act),
  }));
  check('目录右键菜单：新建子目录 / 重命名 / 导入到此处 / 删除', dirMenu.kind === 'dir' && dirMenu.acts.join(',') === 'new-subdir,rename,import,delete', dirMenu);
  await page.click('#noteCtx [data-act="rename"]');
  await page.waitForTimeout(200);
  const renameBox = await page.evaluate(() => {
    const i = document.querySelector('[data-rename]');
    return i ? { value: i.value, focused: document.activeElement === i } : null;
  });
  check('目录重命名：就地输入预填原名并自动聚焦', !!renameBox && renameBox.value === 'e2e重命名目录' && renameBox.focused, renameBox);
  await page.fill('[data-rename]', 'e2e改名目录');
  await page.locator('[data-rename]').press('Enter');
  // 重命名后要等目录树重新渲染（renameDir 里还有一次 commit + refreshTree），固定 sleep 会假失败
  await waitUntil(
    async () =>
      (await page.locator('.tree-dir[data-dir="root/inbox/e2e改名目录"]').count()) === 1 &&
      (await page.locator(dirRowSel).count()) === 0
  );
  check(
    '目录重命名：目录树路径同步更新',
    (await page.locator('.tree-dir[data-dir="root/inbox/e2e改名目录"]').count()) === 1 && (await page.locator(dirRowSel).count()) === 0
  );
  await page.click('.tree-dir[data-dir="root/inbox"]', { button: 'right' });
  await page.waitForTimeout(200);
  const rootMenu = await page.evaluate(() =>
    [...document.querySelectorAll('#noteCtx .ctx-item')].map((b) => [b.dataset.act, !!b.disabled])
  );
  check(
    '普通目录右键：重命名 / 删除均可用（inbox 已去特殊化，隐藏 root 不渲染）',
    JSON.stringify(rootMenu) === JSON.stringify([['new-subdir', false], ['rename', false], ['import', false], ['delete', false]]),
    rootMenu
  );
  await page.keyboard.press('Escape');
  await page.waitForTimeout(150);
  await page.click('.tree-dir[data-dir="root/inbox/e2e改名目录"]', { button: 'right' });
  await page.waitForTimeout(150);
  await page.click('#noteCtx [data-act="delete"]');
  await page.waitForTimeout(250);
  const confirmTxt = await page.evaluate(() => document.querySelector('#confirmText')?.textContent || '');
  check('删除空目录：二次确认文案含目录名', confirmTxt.includes('e2e改名目录'), confirmTxt);
  await page.click('#confirmYes');
  await waitUntil(async () => (await page.locator('.tree-dir[data-dir="root/inbox/e2e改名目录"]').count()) === 0);
  check('删除空目录：确认后目录从树中移除', (await page.locator('.tree-dir[data-dir="root/inbox/e2e改名目录"]').count()) === 0);

  console.log('\n[14] 选区失焦清除');
  await resetAndOpen(page, noteId, '第一段文字\n\n第二段文字\n');
  await selectOffsets(page, 0, 5);
  const selBeforeOut = await page.evaluate(() => getSelection().toString());
  await page.click('#metaWords');
  await page.waitForTimeout(300);
  const selAfterOut = await page.evaluate(() => ({ text: getSelection().toString(), ranges: getSelection().rangeCount }));
  check(
    '选中文本后点编辑器外部：落在编辑器里的选区被清空',
    selBeforeOut === '第一段文字' && selAfterOut.text === '',
    { selBeforeOut, selAfterOut }
  );
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.waitForTimeout(300);
  const selBackIn = await page.evaluate(() => ({
    text: getSelection().toString(),
    focused: !!document.activeElement && !!document.activeElement.closest('#edVditor'),
  }));
  check('回到编辑器：不残留高亮选区，光标已回到编辑器', selBackIn.text === '' && selBackIn.focused, selBackIn);

  // 切到别的应用 / 标签页：window blur 也要清掉选区（此时焦点还在编辑器里）
  await selectOffsets(page, 0, 5);
  const selBeforeWinBlur = await page.evaluate(() => getSelection().toString());
  await page.evaluate(() => window.dispatchEvent(new Event('blur')));
  await page.waitForTimeout(150);
  const selAfterWinBlur = await page.evaluate(() => ({ text: getSelection().toString(), ranges: getSelection().rangeCount }));
  check(
    '窗口失焦（window blur）：选区被清空',
    selBeforeWinBlur === '第一段文字' && selAfterWinBlur.text === '',
    { selBeforeWinBlur, selAfterWinBlur }
  );

  // 页面被隐藏（切标签页）：visibilitychange → hidden 也要清掉选区
  await selectOffsets(page, 0, 5);
  const selBeforeHide = await page.evaluate(() => getSelection().toString());
  const selAfterHide = await page.evaluate(() => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' });
    document.dispatchEvent(new Event('visibilitychange'));
    const text = getSelection().toString();
    delete document.visibilityState;
    return { text, state: document.visibilityState };
  });
  check(
    '页面隐藏（visibilitychange → hidden）：选区被清空',
    selBeforeHide === '第一段文字' && selAfterHide.text === '' && selAfterHide.state === 'visible',
    { selBeforeHide, selAfterHide }
  );

  // 选区在编辑器外面时不误清
  const outsideSel = await page.evaluate(() => {
    const hint = document.querySelector('.editor-hint');
    if (!hint) return { missing: true };
    const r = document.createRange();
    r.selectNodeContents(hint);
    const s = getSelection();
    s.removeAllRanges();
    s.addRange(r);
    const before = s.toString().trim().length;
    window.dispatchEvent(new Event('blur'));
    return { before, after: getSelection().toString().trim().length };
  });
  check('选区落在编辑器外时不被误清', !outsideSel.missing && outsideSel.before > 0 && outsideSel.after > 0, outsideSel);

  // 工具栏按钮（@mousedown.prevent）不该被失焦清理打断：选区保留、加粗照常生效
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 0, 5);
  await page.click('.tb[data-md="bold"]');
  await page.waitForTimeout(300);
  const boldSel = await page.evaluate(() => getSelection().toString());
  await page.keyboard.press('Control+s');
  const boldSaved = await waitSaved(page, noteId, (c) => c.startsWith('**第一段文字**'));
  check(
    '工具栏加粗不回归：点按钮不清选区，仍正常加粗',
    boldSel === '第一段文字' && boldSaved === '**第一段文字**\n\n第二段文字\n',
    { boldSel, boldSaved }
  );

  // 图片按钮插入不回归：选区被清理不影响 savedImgRange 流程，图片照常另起一行插入
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 5, 5);
  const [fcBlur] = await Promise.all([page.waitForEvent('filechooser'), page.click('.tb[data-md="image"]')]);
  await fcBlur.setFiles({ name: 'afterblur.png', mimeType: 'image/png', buffer: Buffer.from(PNG_1X1, 'base64') });
  await page.waitForTimeout(1200);
  await page.keyboard.press('Control+s');
  const blurImgSaved = await waitSaved(page, noteId, (c) => /!\[afterblur\]\(/.test(c));
  check(
    '图片按钮不回归：选图后仍另起一行插入',
    /^第一段文字\n\n!\[afterblur\]\(\/attachments\/\d{4}\/\d{2}\/[^)]+\.png\)\n\n第二段文字\n$/.test(blurImgSaved),
    blurImgSaved
  );

  // 源码模式：选区在 textarea 里，失焦清理不碰它
  await resetAndOpen(page, noteId, BASE_MD);
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+e');
  await waitSource(page, true);
  const srcSel = await page.evaluate(() => {
    const ta = document.querySelector('#srcInput');
    if (!ta || document.querySelector('#srcPane')?.hidden) return { missing: true };
    ta.focus();
    ta.setSelectionRange(0, 5);
    window.dispatchEvent(new Event('blur'));
    document.dispatchEvent(new Event('visibilitychange'));
    return { start: ta.selectionStart, end: ta.selectionEnd, value: ta.value };
  });
  check(
    '源码模式：失焦清理不影响 textarea 自身选区与文本',
    !srcSel.missing && srcSel.start === 0 && srcSel.end === 5 && srcSel.value === BASE_MD,
    srcSel
  );
  await page.keyboard.press('Control+e');
  await waitSource(page, false);
  check(
    '源码模式返回 IR：内容仍在',
    await page.evaluate(() => {
      const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return !!el && el.innerText.includes('第一段文字') && el.innerText.includes('第二段文字');
    })
  );

  console.log('\n[15] 手机端：B 方案同版锁定 + 隐藏工具栏与源码按钮');
  // 手机断点：与 styles.css 的 @media (max-width: 880px) 一致
  await page.setViewportSize({ width: 390, height: 780 });
  await resetAndOpen(page, noteId, BASE_MD);

  const mob = () =>
    page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      const active = document.activeElement;
      const sel = getSelection();
      const done = document.querySelector('#mobileDoneBtn');
      return {
        pre: !!pre,
        ce: pre ? pre.getAttribute('contenteditable') : 'NO_PRE',
        locked: pre ? pre.classList.contains('is-locked') : false,
        tools: !!document.querySelector('#mdTools'),
        sourceBtn: !!document.querySelector('#sourceBtn'),
        // 注意：「完成」按钮是 position:fixed，offsetParent 恒为 null，这里按几何可见性判断
        doneBtn: !!done && done.getBoundingClientRect().width > 0 && getComputedStyle(done).display !== 'none',
        activeInEditor: !!active && !!active.closest && !!active.closest('#edVditor'),
        activeTag: active ? active.tagName : '',
        selText: sel ? sel.toString() : '',
        selRanges: sel ? sel.rangeCount : -1,
        text: pre ? pre.innerText : '',
      };
    });

  /** 点正文里含 needle 的那一段（返回点击坐标；点不到返回 null） */
  const tapBlock = async (needle) => {
    const pos = await page.evaluate((needle) => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      if (!pre) return null;
      const block = [...pre.children].find((c) => (c.textContent || '').includes(needle));
      if (!block) return null;
      const r = block.getBoundingClientRect();
      if (r.width <= 0 || r.height <= 0) return null;
      return { x: Math.round(r.left + Math.min(24, r.width / 2)), y: Math.round(r.top + r.height / 2) };
    }, needle);
    if (!pos) return null;
    await page.mouse.click(pos.x, pos.y);
    await page.waitForTimeout(350);
    return pos;
  };

  const m0 = await mob();
  check('手机端：不展示 Markdown 工具条（#mdTools 不存在）', m0.pre && m0.tools === false, m0);
  check('手机端：不展示源码模式按钮（#sourceBtn 不存在）', m0.sourceBtn === false, m0);
  check(
    '进入笔记默认锁定：contenteditable=false、无光标、未聚焦、无「完成」按钮',
    m0.ce === 'false' && m0.locked && !m0.activeInEditor && m0.doneBtn === false && m0.selText === '',
    m0
  );

  // 锁定态：直接敲键盘不会改动内容
  await page.keyboard.type('X');
  await page.waitForTimeout(200);
  const m0b = await mob();
  check('锁定时键盘输入不落进正文', m0b.text === m0.text && !m0b.text.includes('X'), m0b.text);

  // 点正文一行 → 解锁 + 光标定位到点击处（且不留文本选区）
  const t1 = await tapBlock('第二段文字');
  const m1 = await mob();
  check(
    '点正文一行：解除锁定、光标进入编辑区、出现「完成」按钮',
    !!t1 && m1.ce === 'true' && !m1.locked && m1.activeInEditor && m1.doneBtn,
    { t1, m1 }
  );
  check('点正文一行：只留下折叠光标，没有文本选区', m1.selText === '' && m1.selRanges <= 1, m1);

  // 解锁后输入：文字落在点击的那一段（不是第一段、也不是文末之外）
  await page.keyboard.type('MOB');
  await page.waitForTimeout(400);
  const m2 = await mob();
  const mobLines = m2.text
    .split('\n')
    .map((t) => t.trim())
    .filter(Boolean);
  check(
    '解锁后可直接输入，且落在点击的段落里',
    mobLines[0] === '第一段文字' && mobLines[1] && mobLines[1].includes('MOB'),
    { lines: mobLines }
  );

  // 点「完成」：收键盘 + 重新锁定，内容照常落盘
  await page.click('#mobileDoneBtn');
  await page.waitForTimeout(400);
  const m3 = await mob();
  check(
    '点「完成」：重新锁定、按钮消失、焦点离开编辑区',
    m3.ce === 'false' && m3.locked && !m3.doneBtn && !m3.activeInEditor && m3.selText === '',
    m3
  );
  await page.keyboard.press('Control+s');
  const mobSaved = await waitSaved(page, noteId, (c) => c.includes('MOB'));
  check('手机端编辑后落盘（内容写回笔记）', /第一段文字\n\n[^\n]*MOB/.test(mobSaved) || mobSaved.includes('MOB'), mobSaved);

  // 再次解锁后点编辑器外部：焦点离开即重新锁定
  const t2 = await tapBlock('第一段文字');
  const m4 = await mob();
  await page.click('#metaWords');
  await page.waitForTimeout(400);
  const m5 = await mob();
  check(
    '焦点离开编辑器（点外部）后重新锁定',
    !!t2 && m4.ce === 'true' && m5.ce === 'false' && m5.locked && !m5.doneBtn,
    { m4, m5 }
  );

  // 新建草稿不锁：直接可写并聚焦（保持速记体验）
  await page.click('#newBtnTop');
  await page.waitForTimeout(700);
  const m6 = await mob();
  check(
    '手机端新建草稿不锁：直接可写、自动聚焦、无「完成」按钮',
    m6.ce === 'true' && !m6.locked && !m6.doneBtn && m6.activeInEditor,
    m6
  );
  await page.keyboard.type('MOBDRAFT');
  await page.waitForTimeout(200);
  check('手机端新建草稿可直接输入', (await mob()).text.includes('MOBDRAFT'));

  // 放大回桌面宽度：行为恢复原样（可直接编辑、工具栏与源码按钮都在）
  await page.setViewportSize({ width: 1440, height: 900 });
  await resetAndOpen(page, noteId, BASE_MD);
  const d0 = await mob();
  check(
    '回到桌面宽度：工具栏 / 源码按钮恢复，编辑区默认静默锁定（桌面与移动统一）',
    d0.tools && d0.sourceBtn && d0.ce === 'false' && d0.locked && !d0.doneBtn && !d0.activeInEditor,
    d0
  );
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.waitForTimeout(250);
  check('桌面端点击正文后解锁并可输入', await (async () => {
    const d1 = await mob();
    await page.keyboard.press('Control+End');
    await page.keyboard.type('Z');
    await page.waitForTimeout(300);
    return d1.ce === 'true' && !d1.locked && (await mob()).text.includes('Z');
  })());

  // 桌面端处于源码态时缩到手机宽度：自动退回 IR，不会把用户困在没有出口的源码界面
  await page.click('#sourceBtn');
  await waitSource(page, true);
  await page.setViewportSize({ width: 390, height: 780 });
  await page.waitForTimeout(800);
  const m7 = await mob();
  const srcHidden = await page.evaluate(() => {
    const p = document.querySelector('#srcPane');
    return !p || p.hidden;
  });
  check(
    '缩到手机：自动退出源码模式，回到锁定的 IR 视图',
    srcHidden && m7.ce === 'false' && m7.locked && !m7.sourceBtn,
    { srcHidden, m7 }
  );
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.waitForTimeout(600);

  console.log('\n[15b] 静默锁定 A 方案（桌面与移动统一）');
  {
    await resetAndOpen(page, noteId, '第一段文字\n\n第二段文字\n');
    const lockState = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      const active = document.activeElement;
      const sel = getSelection();
      return {
        ce: pre?.getAttribute('contenteditable'),
        lockedClass: pre?.classList.contains('is-locked'),
        activeInEditor: !!active && !!active.closest && !!active.closest('#edVditor'),
        selText: sel ? sel.toString() : '',
      };
    });
    check('打开已有笔记：默认静默锁定（contenteditable=false、无焦点、无选区）', lockState.ce === 'false' && lockState.lockedClass && !lockState.activeInEditor && lockState.selText === '', lockState);
    await page.keyboard.type('LOCKX');
    await page.waitForTimeout(250);
    check('锁定时直接按键不改内容', !(await page.evaluate(() => document.querySelector('#edVditor .vditor-ir pre.vditor-reset').innerText.includes('LOCKX'))));

    const preBox = await page.locator('#edVditor .vditor-ir pre.vditor-reset').boundingBox();
    await page.mouse.move(preBox.x + preBox.width / 2, preBox.y + 40);
    await page.waitForTimeout(300);
    const hint = await page.evaluate(() => {
      const h = document.querySelector('.ed-lock-hint');
      return { show: !!h, text: h?.textContent || '', opacity: h ? getComputedStyle(h).opacity : '0', extraBtn: !!document.querySelector('#lockEditBtn') };
    });
    check('锁定态 hover 正文出现极淡「点击编辑」提示，无其他常驻 UI', hint.show && hint.text.trim() === '点击编辑' && Number(hint.opacity) > 0 && !hint.extraBtn, hint);
    await page.mouse.move(8, 8);
    await page.waitForTimeout(250);
    check('鼠标移出正文后提示消失（零常驻 UI）', await page.evaluate(() => !document.querySelector('.ed-lock-hint')));

    const tapPos = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      const block = [...pre.children].find((c) => (c.textContent || '').includes('第二段文字'));
      const r = block.getBoundingClientRect();
      return { x: Math.round(r.left + 24), y: Math.round(r.top + r.height / 2) };
    });
    await page.mouse.click(tapPos.x, tapPos.y);
    await page.waitForTimeout(300);
    const unlocked = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return {
        ce: pre.getAttribute('contenteditable'),
        locked: pre.classList.contains('is-locked'),
        active: !!document.activeElement.closest('#edVditor'),
        selText: getSelection().toString(),
        ranges: getSelection().rangeCount,
      };
    });
    check('点正文解锁：contenteditable=true、聚焦编辑区、折叠光标无选区', unlocked.ce === 'true' && !unlocked.locked && unlocked.active && unlocked.selText === '' && unlocked.ranges <= 1, unlocked);
    await page.keyboard.type('ED');
    await page.waitForTimeout(300);
    const typedText = await page.evaluate(() => document.querySelector('#edVditor .vditor-ir pre.vditor-reset').innerText);
    check('解锁后输入落在点击的段落里', typedText.split('\n').map((t) => t.trim()).filter(Boolean)[1]?.includes('ED'), typedText);

    await page.keyboard.press('Escape');
    await page.waitForTimeout(300);
    const escState = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return { ce: pre.getAttribute('contenteditable'), locked: pre.classList.contains('is-locked'), active: !!document.activeElement.closest('#edVditor'), sel: getSelection().toString() };
    });
    check('编辑态按 Esc 重新锁定并清掉选区/焦点', escState.ce === 'false' && escState.locked && !escState.active && escState.sel === '', escState);
    await page.keyboard.type('AFTERESC');
    await page.waitForTimeout(200);
    check('Esc 重锁后键盘输入不落进正文', !(await page.evaluate(() => document.querySelector('#edVditor .vditor-ir pre.vditor-reset').innerText.includes('AFTERESC'))));

    await page.mouse.click(tapPos.x, tapPos.y);
    await page.waitForTimeout(250);
    await page.click('#metaWords');
    await page.waitForTimeout(300);
    const blurLock = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return { ce: pre.getAttribute('contenteditable'), locked: pre.classList.contains('is-locked') };
    });
    check('焦点离开编辑器（点元信息行）后重新锁定', blurLock.ce === 'false' && blurLock.locked, blurLock);

    // 锁定态点工具条：先解锁并恢复上次编辑光标，再执行格式命令
    await page.mouse.click(tapPos.x, tapPos.y);
    await page.waitForTimeout(250);
    await selectOffsets(page, 0, 5);
    await page.click('#metaWords');
    await page.waitForTimeout(250);
    const lockedBeforeBold = await page.evaluate(() => document.querySelector('#edVditor .vditor-ir pre.vditor-reset').getAttribute('contenteditable'));
    await page.click('.tb[data-md="bold"]');
    await page.waitForTimeout(400);
    const afterTool = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return { ce: pre.getAttribute('contenteditable'), text: pre.innerText };
    });
    await page.keyboard.press('Control+s');
    await page.waitForTimeout(1200);
    const savedBold = await page.evaluate(async (id) => (await (await fetch('/api/notes/' + id)).json()).content, noteId);
    check(
      '锁定态点工具条：先解锁并恢复上次光标，加粗生效',
      lockedBeforeBold === 'false' && afterTool.ce === 'true' && savedBold.startsWith('**第一段文字**'),
      { lockedBeforeBold, text: afterTool.text.slice(0, 50), savedBold: savedBold.slice(0, 50) }
    );

    // 新建笔记（草稿）不锁，直接聚焦可写
    await page.click('#newBtn');
    await page.waitForTimeout(700);
    const draftState = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return { ce: pre.getAttribute('contenteditable'), locked: pre.classList.contains('is-locked'), active: document.activeElement === pre };
    });
    check('新建笔记（草稿）不锁：直接聚焦可写', draftState.ce === 'true' && !draftState.locked && draftState.active, draftState);
    await page.keyboard.type('速记草稿');
    await page.waitForTimeout(250);
    check('草稿可直接输入', (await page.evaluate(() => document.querySelector('#edVditor .vditor-ir pre.vditor-reset').innerText)).includes('速记草稿'));

    // 锁定态 Ctrl+E 直接进源码模式；返回 IR 重新锁定
    await resetAndOpen(page, noteId, '第一段文字\n\n第二段文字\n');
    await page.keyboard.press('Control+e');
    await waitSource(page, true);
    const srcLocked = await page.evaluate(() => ({
      paneVisible: !document.querySelector('#srcPane').hidden,
      focused: document.activeElement === document.querySelector('#srcInput'),
    }));
    check('锁定态 Ctrl+E 可直接进入源码模式（textarea 可编辑）', srcLocked.paneVisible && srcLocked.focused, srcLocked);
    await page.keyboard.press('Control+e');
    await waitSource(page, false);
    await page.waitForTimeout(250);
    const backLocked = await page.evaluate(() => {
      const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
      return { ce: pre.getAttribute('contenteditable'), locked: pre.classList.contains('is-locked') };
    });
    check('从源码模式返回 IR 后重新锁定', backLocked.ce === 'false' && backLocked.locked, backLocked);

    // 单键 N：打开锁定笔记（焦点在 body）时按 n 不误建草稿
    await resetAndOpen(page, noteId, '第一段文字\n\n第二段文字\n');
    const titleBeforeN = await page.evaluate(() => document.querySelector('#noteTitle')?.value || '');
    await page.keyboard.press('n');
    await page.waitForTimeout(500);
    const afterN = await page.evaluate(() => ({
      title: document.querySelector('#noteTitle')?.value || '',
      text: document.querySelector('#edVditor .vditor-ir pre.vditor-reset')?.innerText || '',
      hidden: document.querySelector('#editorWrap')?.hidden,
    }));
    check(
      '打开锁定笔记时按单键 n 不会误新建草稿（仍停留在当前笔记）',
      titleBeforeN.length > 0 && afterN.title === titleBeforeN && !afterN.hidden && afterN.text.includes('第一段文字'),
      { titleBeforeN, afterN }
    );

    // 空视图（无打开笔记）按 n 仍可新建草稿
    await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: null, dir: 'root/inbox', tag: null });
    await page.reload({ waitUntil: 'networkidle' });
    await page.waitForTimeout(500);
    const emptyBefore = await page.evaluate(
      () => !document.querySelector('#editorWrap:not([hidden])') && !!document.querySelector('.empty-view:not([hidden])')
    );
    await page.keyboard.press('n');
    await page.waitForTimeout(700);
    const afterNEmpty = await page.evaluate(() => ({
      editorVisible: !!document.querySelector('#editorWrap:not([hidden])'),
      ce: document.querySelector('#edVditor .vditor-ir pre.vditor-reset')?.getAttribute('contenteditable'),
    }));
    check('空视图（无打开笔记）按 n 仍可新建草稿', emptyBefore && afterNEmpty.editorVisible && afterNEmpty.ce === 'true', { emptyBefore, afterNEmpty });
  }

  console.log('\n[16] 编辑器交互对齐主流：空行 / 空文档 / 失焦工具条 / 光标 / 表格 / 列表键盘');
  const putCaretInText = async (text, offset) => {
    await unlockEditor(page);
    return page.evaluate(
      ({ text, offset }) => {
        const el = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
        el.focus();
        const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, {
          acceptNode(n) {
            if (n.parentElement && n.parentElement.closest('.vditor-ir__marker')) return NodeFilter.FILTER_REJECT;
            return n.nodeValue.includes(text) ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
          },
        });
        const n = walker.nextNode();
        if (!n) return false;
        const r = document.createRange();
        r.setStart(n, n.nodeValue.indexOf(text) + offset);
        r.collapse(true);
        const s = getSelection();
        s.removeAllRanges();
        s.addRange(r);
        return true;
      },
      { text, offset }
    );
  };
  const pickList = async (kind) => {
    // 需求 1（方案 B）：列表三件套直接平铺在工具条上，点一次即插入 / 取消
    await page.click(`.tb[data-md="${kind}"]`);
    await page.waitForTimeout(300);
  };

  // 16.1 空行点击列表 / 引用：直接出现空列表项，输入文字后落盘
  await resetAndOpen(page, noteId, '第一段\n\n第二段\n');
  await selectOffsets(page, 3, 3);
  await page.keyboard.press('Enter');
  await page.waitForTimeout(250);
  await pickList('ul');
  const emptyLi = await page.evaluate(() => {
    const lis = document.querySelectorAll('#edVditor .vditor-ir pre.vditor-reset > ul > li');
    return lis.length === 1 && lis[0].textContent.trim() === '';
  });
  await page.keyboard.type('条目');
  await page.waitForTimeout(250);
  const emptyLineMd = await saveAndGet(page, noteId);
  check(
    '空行点击无序列表：显示空列表项，输入后可落盘',
    emptyLi && emptyLineMd === '第一段\n\n- 条目\n\n第二段\n',
    { emptyLi, emptyLineMd }
  );

  // 16.2 空文档新草稿点有序列表：不用先输入文字
  await resetAndOpen(page, noteId, '基线\n');
  await page.click('#newBtn');
  await page.waitForTimeout(600);
  await pickList('ol');
  const draftOl = await page.evaluate(() => {
    const li = document.querySelector('#edVditor .vditor-ir pre.vditor-reset > ol > li');
    return !!li && li.textContent.trim() === '';
  });
  await page.keyboard.type('第一项');
  await page.keyboard.press('Enter');
  await page.keyboard.type('第二项');
  await page.waitForTimeout(300);
  const draftOlItems = await page.evaluate(() =>
    [...document.querySelectorAll('#edVditor .vditor-ir pre.vditor-reset > ol > li')].map((li) => li.textContent.trim())
  );
  check(
    '新草稿空文档点击有序列表：直接生成序号并可续写',
    draftOl && draftOlItems.join('|') === '第一项|第二项',
    { draftOl, draftOlItems }
  );

  // 16.3 焦点在标题栏时点工具条：恢复上次编辑光标并生效
  await resetAndOpen(page, noteId, '目标文字\n');
  await putCaretInText('目标文字', 2);
  await page.waitForTimeout(80);
  await page.click('#noteTitle');
  await page.waitForTimeout(150);
  await pickList('ul');
  const blurredCaret = await page.evaluate(() => {
    const s = getSelection();
    if (!s.rangeCount) return null;
    const r = s.getRangeAt(0);
    return { offset: r.startOffset, collapsed: r.collapsed };
  });
  const blurredMd = await saveAndGet(page, noteId);
  check(
    '焦点在标题栏时点列表仍生效，并保持上次光标偏移',
    blurredMd === '- 目标文字\n' && blurredCaret && blurredCaret.collapsed && blurredCaret.offset === 2,
    { blurredMd, blurredCaret }
  );

  // 16.4 空行插入表格：渲染为表格而不是裸 Markdown 文本，占位可直接输入替换
  await resetAndOpen(page, noteId, '第一段\n\n第二段\n');
  await selectOffsets(page, 3, 3);
  await page.keyboard.press('Enter');
  await page.waitForTimeout(250);
  await page.click('.tb[data-md="table"]');
  await page.waitForTimeout(150);
  await page.click('#tableMenu .tcell[data-r="2"][data-c="2"]');
  await page.waitForTimeout(300);
  const tableState = await page.evaluate(() => {
    const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    return {
      table: !!pre.querySelector('table'),
      raw: pre.innerText.includes('| 列 1'),
      selected: getSelection().toString(),
    };
  });
  await page.keyboard.type('A');
  await page.waitForTimeout(250);
  const tableMd = await saveAndGet(page, noteId);
  check(
    '空行插入表格：渲染为表格、无裸 Markdown 文本、占位可直接替换',
    tableState.table && !tableState.raw && tableState.selected === '列 1' && tableMd.startsWith('第一段\n') && tableMd.includes('| A | 列 2 |'),
    { tableState, tableMd }
  );

  // 16.5 列表键盘：Tab / Shift+Tab 缩进，行首 Backspace 取消列表不吞并
  await resetAndOpen(page, noteId, '- 父项\n- 子项\n');
  await putCaretInText('子项', 2);
  await page.waitForTimeout(80);
  await page.keyboard.press('Tab');
  await page.waitForTimeout(300);
  const indentMd = await saveAndGet(page, noteId);
  await page.keyboard.press('Shift+Tab');
  await page.waitForTimeout(300);
  const outdentMd = await saveAndGet(page, noteId);
  check(
    '列表项末尾按 Tab 缩进、Shift+Tab 反缩进',
    indentMd === '- 父项\n  - 子项\n' && outdentMd === '- 父项\n- 子项\n',
    { indentMd, outdentMd }
  );
  await resetAndOpen(page, noteId, '- 甲\n- 乙\n');
  await putCaretInText('乙', 0);
  await page.waitForTimeout(80);
  await page.keyboard.press('Backspace');
  await page.waitForTimeout(300);
  const backspaceMd = await saveAndGet(page, noteId);
  check('第二项行首 Backspace：变回普通段落，不与上一项合并文字', backspaceMd === '- 甲\n\n乙\n', backspaceMd);

  // 16.6 表格单元格内点击列表 / 引用 / 标题：不得把整张表格改写成列表文本
  await resetAndOpen(page, noteId, '| 周一 | 周二 |\n| --- | --- |\n| 上午 | 下午 |\n');
  await putCaretInText('上午', 0);
  await page.waitForTimeout(80);
  await pickList('ol');
  await page.click('.tb[data-md="quote"]');
  await page.waitForTimeout(300);
  await page.click('.tb[data-md="head"]');
  await page.waitForTimeout(150);
  await page.click('#headMenu [data-level="2"]');
  await page.waitForTimeout(300);
  const tableCellState = await page.evaluate(() => {
    const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    return {
      tables: pre.querySelectorAll('table').length,
      blockKinds: [...pre.children].map((e) => e.tagName),
      hasListOrHeading: !!pre.querySelector('ol,ul,blockquote,h1,h2'),
      cells: [...pre.querySelectorAll('td,th')].map((x) => x.textContent.trim()),
    };
  });
  const tableCellMd = await saveAndGet(page, noteId);
  check(
    '表格单元格点击有序列表 / 引用 / 标题：表格保持完整，不变成列表文本',
    tableCellState.tables === 1 &&
      tableCellState.blockKinds.join(',') === 'TABLE' &&
      !tableCellState.hasListOrHeading &&
      tableCellState.cells.join('|') === '周一|周二|上午|下午' &&
      tableCellMd.includes('| 上午 | 下午 |'),
    { tableCellState, tableCellMd }
  );

  // 16.7 代码块内点击列表 / 标题：不得把代码块改写成列表
  await resetAndOpen(page, noteId, '```js\nconst a = 1\n```\n');
  await putCaretInText('const a = 1', 2);
  await page.waitForTimeout(80);
  await pickList('ol');
  await page.click('.tb[data-md="head"]');
  await page.waitForTimeout(150);
  await page.click('#headMenu [data-level="2"]');
  await page.waitForTimeout(300);
  const codeBlockState = await page.evaluate(() => {
    const pre = document.querySelector('#edVditor .vditor-ir pre.vditor-reset');
    return {
      blockKinds: [...pre.children].map((e) => e.tagName),
      hasListOrHeading: !!pre.querySelector('ol,ul,blockquote,h1,h2'),
      code: (pre.querySelector('code')?.textContent || '').trim(),
    };
  });
  const codeBlockMd = await saveAndGet(page, noteId);
  check(
    '代码块内点击有序列表 / 标题：代码块保持完整',
    codeBlockState.blockKinds.join(',') === 'DIV' &&
      !codeBlockState.hasListOrHeading &&
      codeBlockState.code === 'const a = 1' &&
      codeBlockMd.includes('const a = 1') &&
      codeBlockMd.includes('```js'),
    { codeBlockState, codeBlockMd }
  );

  // 导入按钮的 data-phase / data-state 快照（需求 5：idle|upload|fly|bg|done）
  const btnPhase = () =>
    page.evaluate(() => {
      const b = document.querySelector('#importBtn');
      return {
        phase: b?.dataset.phase || '',
        state: b?.dataset.state || '',
        variant: b?.dataset.variant || '',
        title: b?.title || '',
        p: b?.style.getPropertyValue('--p') || '',
      };
    });
  const toastText = () => page.evaluate(() => (document.querySelector('#toast')?.textContent || '').trim());

  // [17] 导入笔记：单页（不区分格式）+ 上传成功自动关闭 + 根目录/右键入口 + 后台自动完成 + 撤销
  console.log('\n[17] 导入笔记（单页 / 根目录与右键入口 / 自动转后台 / 撤销）');
  {
    const os = require('os');
    const path = require('path');
    const impDir = fs.mkdtempSync(path.join(os.tmpdir(), 'zfook-imp-'));
    const mdA = '---\ntitle: 导入测试A\ntags: [导入]\n---\n# 第一章\n\n正文A\n';
    const mdB = '# 导入测试B\n\n正文B\n';
    const txt = '导入测试TXT\n\n第一段\n第二行\n\n第二段';
    fs.writeFileSync(path.join(impDir, 'a.md'), mdA);
    fs.writeFileSync(path.join(impDir, 'b.md'), mdB);
    fs.writeFileSync(path.join(impDir, 't.txt'), txt);

    // 先把左侧选中目录切到别处，验证左上方入口仍默认导到根目录（与 inbox、notes 平级）
    const selDir = 'root/inbox/导入时选中的目录';
    await page.evaluate(async (p) => {
      await fetch('/api/dirs', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ path: p }) });
    }, selDir);
    await resetAndOpen(page, noteId, '导入前选中目录\n');
    await page.click(`.tree-dir[data-dir="${selDir}"] .tname`);
    await waitUntil(
      async () => (await page.evaluate(async () => (await (await fetch('/api/ui')).json()).dir)) === selDir,
      4000
    );
    const dirBefore = await page.evaluate(async () => (await (await fetch('/api/ui')).json()).dir);
    const inboxBefore = await page.evaluate(async () => {
      const tree = await fetch('/api/tree').then((r) => r.json());
      const inbox = (tree.root.dirs || []).find((r) => r.path === 'root/inbox');
      return { notes: (inbox?.notes || []).length, dirs: (inbox?.dirs || []).length };
    });

    await page.click('#importBtn');
    await page.waitForTimeout(150);
    check('导入弹窗从侧栏按钮打开', await page.locator('#importOverlay.open').isVisible());
    check(
      '单页弹窗：没有步骤条 / 没有格式卡片',
      (await page.locator('#importDlg .imp-steps').count()) === 0 && (await page.locator('#importDlg .imp-src').count()) === 0
    );
    check('未选文件时上传禁用', await page.locator('#impNext').isDisabled());
    const targetInfo = await page.evaluate(() => ({
      value: document.querySelector('#impTarget')?.value ?? null,
      label: document.querySelector('#impTarget')?.selectedOptions?.[0]?.textContent?.trim() || '',
      note: (document.querySelector('#impTargetNote')?.textContent || '').trim(),
    }));
    check(
      '左上方入口默认根目录（与 inbox、notes 平级，不跟随左侧选中目录）',
      dirBefore === selDir &&
        targetInfo.value === 'root' &&
        targetInfo.label.includes('根目录') &&
        targetInfo.note.includes('根目录') &&
        targetInfo.note.includes('默认导入到根目录'),
      { dirBefore, targetInfo }
    );
    check('主按钮文案为「上传」', (await page.locator('#impNext').innerText()).trim() === '上传');

    await page.setInputFiles('#importDlg input[data-imp-file]', [path.join(impDir, 'a.md'), path.join(impDir, 'b.md'), path.join(impDir, 't.txt')]);
    await page.waitForTimeout(120);
    const sumInfo = await page.evaluate(() => ({
      count: (document.querySelector('#impPickedCount')?.textContent || '').trim(),
      size: (document.querySelector('#impPickedSize')?.textContent || '').trim(),
      chips: document.querySelectorAll('#importDlg .imp-chip').length,
      listVisible: !!document.querySelector('#impPickedList'),
      optionsVisible: !!document.querySelector('#importDlg .imp-opts'),
      dirsChecked: document.querySelector('#impKeepDirs')?.checked,
      timeChecked: document.querySelector('#impKeepMtime')?.checked,
      radios: document.querySelectorAll('#importDlg input[type="radio"][name="impConflict"]').length,
    }));
    check(
      '已选只报文件数与总大小（不分类、无格式芯片）',
      sumInfo.count === '3' && /^[\d.]+ (B|KB|MB)$/.test(sumInfo.size) && sumInfo.chips === 0 && sumInfo.listVisible === false,
      sumInfo
    );
    check(
      '导入选项两行常显且默认已选好（重名 / 保留目录结构 / 保留修改时间）',
      sumInfo.optionsVisible && sumInfo.dirsChecked === true && sumInfo.timeChecked === true && sumInfo.radios === 2,
      sumInfo
    );
    await page.click('#impPickedToggle');
    await page.waitForTimeout(120);
    const rows = await page.locator('#impPickedList .imp-picked-f').count();
    const rowText = await page.locator('#impPickedList').innerText();
    check(
      '展开列表只显示文件名与大小（无类型标签 / 解析方式）',
      rows === 3 && rowText.includes('a.md') && !rowText.includes('将按') && !rowText.includes('Markdown 解析') && !rowText.includes('TXT 解析'),
      { rows, rowText }
    );

    await page.click('#impNext');
    const autoClosed = await waitUntil(async () => !(await page.locator('#importOverlay.open').isVisible()), 10000);
    check(
      '上传成功自动关闭弹窗（没有成功页 / 结果页）',
      autoClosed && (await page.locator('#impDoneSummary').count()) === 0 && (await page.locator('#impResultList').count()) === 0
    );
    await waitUntil(async () => (await btnPhase()).state === 'done', 20000, 40);
    const doneBtn = await btnPhase();
    const doneBubble = ((await page.locator('#impBubble').textContent()) || '').trim();
    check(
      '后台完成：按钮变完成态（data-state=done / 方案 B）+ 气泡「导入完成 · 目录已自动刷新」',
      doneBtn.state === 'done' && doneBtn.variant === 'B' && doneBubble.includes('导入完成 · 目录已自动刷新'),
      { doneBtn, doneBubble }
    );
    const treeAuto = await waitUntil(
      async () =>
        await page.evaluate(() => {
          const t = document.querySelector('#tree').innerText;
          const rootDir = document.querySelector('.tree-dir[data-dir="root/导入"]');
          const open = rootDir?.querySelector('.caret')?.getAttribute('aria-expanded');
          return t.includes('导入测试A') && t.includes('导入测试B') && t.includes('导入测试TXT') && open === 'true';
        }),
      8000
    );
    check('根目录导入：散文件进顶层「导入」目录并自动展开显示新笔记（无需确认）', treeAuto, await page.evaluate(() => document.querySelector('#tree').innerText.slice(0, 300)));
    const afterTree = await page.evaluate(async () => {
      const tree = await fetch('/api/tree').then((r) => r.json());
      const roots = (tree.root.dirs || []).map((r) => r.path);
      const inbox = (tree.root.dirs || []).find((r) => r.path === 'root/inbox');
      const imp = (tree.root.dirs || []).find((r) => r.path === 'root/导入');
      return { roots, inboxNotes: (inbox?.notes || []).length, inboxDirs: (inbox?.dirs || []).length, impNotes: (imp?.notes || []).length };
    });
    check(
      '根目录导入落顶层「导入」目录（与 inbox、notes 平级），inbox 不被写入',
      afterTree.roots.slice(0, 2).join(',') === 'root/inbox,root/notes' &&
        afterTree.roots.includes('root/导入') &&
        afterTree.impNotes === 3 &&
        afterTree.inboxNotes === inboxBefore.notes &&
        afterTree.inboxDirs === inboxBefore.dirs,
      { afterTree, inboxBefore }
    );
    // 完成态点导入按钮 = 打开小面板（可看本次结果并撤销）
    await page.click('#importBtn');
    await page.waitForTimeout(280);
    const panelDone = await page.evaluate(() => {
      const el = document.querySelector('#impPanel');
      const cs = el ? getComputedStyle(el) : null;
      return {
        visible: !!el && cs.visibility === 'visible' && cs.opacity === '1',
        title: (el?.querySelector('.p-title')?.textContent || '').trim(),
        pct: (el?.querySelector('#impPanelPct')?.textContent || '').trim(),
        meta: (el?.querySelector('#impPanelMeta')?.textContent || '').trim(),
        undo: !!el?.querySelector('#impPanelUndo'),
        cancel: !!el?.querySelector('#impPanelCancel'),
      };
    });
    check(
      '完成态小面板：导入完成 + 已导入 3 篇 + 撤销本次导入',
      panelDone.visible && panelDone.title.includes('导入完成') && panelDone.pct === '完成' && panelDone.meta.includes('已导入 3 篇') && panelDone.undo && !panelDone.cancel,
      panelDone
    );
    const noteA = await page.evaluate(async () => {
      const tree = await fetch('/api/tree').then((r) => r.json());
      const imp = (tree.root.dirs || []).find((r) => r.path === 'root/导入');
      const hit = (imp?.notes || []).find((n) => n.title === '导入测试A');
      return hit ? (await fetch('/api/notes/' + hit.id)).json() : null;
    });
    check('Markdown front matter title/tags 保留', !!noteA && noteA.title === '导入测试A' && (noteA.tags || []).includes('导入') && noteA.content.includes('# 第一章'), noteA);
    // 再点导入按钮收起面板（完成态静默复位）
    await page.click('#importBtn');
    await page.waitForTimeout(260);
    check('再点导入按钮收起面板', (await page.evaluate(() => getComputedStyle(document.querySelector('#impPanel')).visibility)) === 'hidden');
    await waitUntil(async () => (await btnPhase()).phase === 'idle', 4000);

    // 再次导入同名 txt：重名策略选「跳过」
    await page.click('#importBtn');
    await page.waitForTimeout(180);
    check('重新打开弹窗回到干净的单页（已选文件已清空）', (await page.locator('#impPick').isVisible()) && (await page.locator('#impNext').innerText()).trim() === '上传');
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 't.txt'));
    await page.waitForTimeout(100);
    await page.locator('#importDlg input[type="radio"][value="skip"]').check();
    await page.click('#impNext');
    await waitUntil(async () => !(await page.locator('#importOverlay.open').isVisible()), 10000);
    await waitUntil(async () => (await btnPhase()).state === 'done', 20000, 40);
    await page.click('#importBtn');
    await page.waitForTimeout(280);
    const skipMeta = (await page.locator('#impPanelMeta').innerText()).trim();
    const txtCount = await page.evaluate(() => (document.querySelector('#tree').innerText.match(/导入测试TXT/g) || []).length);
    check('重名跳过：已导入 0 篇，目录里没有重复的导入测试TXT', skipMeta.includes('已导入 0 篇') && txtCount === 1, { skipMeta, txtCount });
    await page.click('#importBtn');
    await waitUntil(async () => (await btnPhase()).phase === 'idle', 4000);

    // 再导入同名 txt：自动加序号（默认）
    await page.click('#importBtn');
    await page.waitForTimeout(180);
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 't.txt'));
    await page.waitForTimeout(100);
    await page.click('#impNext');
    await waitUntil(async () => !(await page.locator('#importOverlay.open').isVisible()), 10000);
    await waitUntil(async () => (await btnPhase()).state === 'done', 20000, 40);
    await page.click('#importBtn');
    await page.waitForTimeout(280);
    const renameMeta = (await page.locator('#impPanelMeta').innerText()).trim();
    check('导入后标题自动加序号（导入测试TXT (2)）', renameMeta.includes('已导入 1 篇') && (await page.locator('#tree').innerText()).includes('导入测试TXT (2)'), renameMeta);
    await page.click('#impPanelUndo');
    await page.waitForFunction(() => !document.querySelector('#tree').innerText.includes('导入测试TXT (2)'), null, { timeout: 10000 }).catch(() => {});
    check('撤销本次导入：笔记移入回收站', !(await page.locator('#tree').innerText()).includes('导入测试TXT (2)'));
    check('撤销后 Toast 提示', (await toastText()).includes('已撤销本次导入'));
    await waitUntil(async () => (await btnPhase()).phase === 'idle', 4000);

    // 断线恢复：先把目录全部折叠，后台任务完成后顶层目标目录应自动展开让新笔记可见
    await page.click('#foldAllBtn');
    await page.waitForTimeout(250);
    const foldedBeforeImport = await page.evaluate(() => document.querySelector('.tree-dir[data-dir="root/导入"] .caret')?.getAttribute('aria-expanded'));
    check('导入前目录处于折叠态', foldedBeforeImport === 'false', foldedBeforeImport);
    await page.click('#importBtn');
    await page.waitForTimeout(180);
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 'a.md'));
    await page.waitForTimeout(100);
    await page.click('#impNext');
    await waitUntil(async () => !(await page.locator('#importOverlay.open').isVisible()), 10000);
    await waitUntil(async () => (await btnPhase()).state === 'done', 20000, 40);
    const importTree = await waitUntil(
      async () =>
        await page.evaluate(() => {
          const t = document.querySelector('#tree').innerText;
          const open = document.querySelector('.tree-dir[data-dir="root/导入"] .caret')?.getAttribute('aria-expanded');
          return t.includes('导入测试A (2)') && open === 'true';
        }),
      8000
    );
    check('后台任务结束后新笔记进目录树（弹窗全程关闭）', importTree);
    check(
      '导入完成后顶层目录折叠态被自动展开（新笔记可见）',
      (await page.evaluate(() => document.querySelector('.tree-dir[data-dir="root/导入"] .caret')?.getAttribute('aria-expanded'))) === 'true'
    );
    await waitUntil(async () => (await btnPhase()).phase === 'idle', 4000);

    // 目录右键「导入到此处…」入口：默认带入该目录并取消
    await page.click('.tree-dir[data-dir="root/inbox"]', { button: 'right' });
    await page.waitForTimeout(150);
    await page.click('#noteCtx [data-act="import"]');
    await page.waitForTimeout(250);
    check('目录右键入口打开导入弹窗', await page.locator('#importOverlay.open').isVisible());
    const ctxNote = (await page.locator('#impTargetNote').innerText()).trim();
    const ctxDirVal = await page.locator('#impTarget').inputValue();
    check(
      '右键入口默认导入到该文件夹（弹窗标注「来自目录右键」）',
      ctxDirVal === 'root/inbox' && ctxNote.includes('导入到此处') && ctxNote.includes('带入该目录 inbox'),
      { ctxDirVal, ctxNote }
    );
    await page.click('#importDlg .imp-foot .plain-btn:not(.primary)');
    await page.waitForTimeout(150);
    check('取消后导入弹窗关闭', !(await page.locator('#importOverlay.open').isVisible()));
    fs.rmSync(impDir, { recursive: true, force: true });
  }

  console.log('\n[18] 需求 1（方案 B 分段紧凑）：列表三件套平铺，无下拉菜单');
  {
    await resetAndOpen(page, noteId, BASE_MD);
    const tb = await page.evaluate(() => {
      const seg = document.querySelector('#tbListGroup');
      const btns = seg ? [...seg.querySelectorAll('button')] : [];
      const tools = [...document.querySelectorAll('#mdTools > *')];
      const idx = (el) => tools.indexOf(el);
      const rects = btns.map((b) => b.getBoundingClientRect());
      const segCs = seg ? getComputedStyle(seg) : null;
      return {
        hasGroup: !!seg,
        bg: segCs ? segCs.backgroundColor : '',
        borderW: segCs ? segCs.borderTopWidth : '',
        radius: segCs ? segCs.borderTopLeftRadius : '',
        kinds: btns.map((b) => b.dataset.md).join(','),
        titles: btns.map((b) => b.title).join(','),
        labels: btns.map((b) => b.getAttribute('aria-label')).join(','),
        icons: btns.map((b) => b.querySelector('use')?.getAttribute('href')).join(','),
        sameRow: rects.length === 3 && rects.every((r) => Math.round(r.top) === Math.round(rects[0].top)),
        gap: rects.length === 3 ? Math.abs(Math.round(rects[1].left - rects[0].right)) : -1,
        divider: btns[1] ? getComputedStyle(btns[1]).boxShadow : '',
        widths: rects.map((r) => Math.round(r.width)).join(','),
        listMenu: !!document.querySelector('#listMenu'),
        legacyBtn: !!document.querySelector('#mdTools [data-md="list"]'),
        quoteIdx: idx(document.querySelector('#mdTools [data-md="quote"]')),
        segIdx: idx(seg),
        codeIdx: idx(document.querySelector('#mdTools [data-md="code"]')),
      };
    });
    check('需求 1B：无下拉菜单（DOM 无 #listMenu、无 data-md="list" 汇总按钮）', !tb.listMenu && !tb.legacyBtn, tb);
    check(
      '需求 1B：三个列表按钮（ul / ol / task）放同一分段容器，同一行、彼此紧贴',
      tb.hasGroup && tb.kinds === 'ul,ol,task' && tb.titles === '无序列表,有序列表,任务列表' && tb.labels === '无序列表,有序列表,任务列表' &&
        tb.icons === '#i-ul,#i-ol,#i-task' && tb.sameRow && tb.gap === 0,
      tb
    );
    check('需求 1B：分段紧凑样式（共享底色 + 1px 边框 + 圆角 + 按钮间细分隔线）', tb.bg !== 'rgba(0, 0, 0, 0)' && tb.borderW === '1px' && tb.radius !== '0px' && tb.divider.includes('inset'), tb);
    check('需求 1B：位置在原列表按钮处（引用之后、代码之前）', tb.quoteIdx >= 0 && tb.segIdx === tb.quoteIdx + 1 && tb.codeIdx === tb.segIdx + 1, tb);

    // 直接点即插入 / 再点取消，全程不弹菜单
    await selectOffsets(page, 0, 0);
    await page.click('#tbListGroup [data-md="ul"]');
    await page.waitForTimeout(320);
    const ulSaved = await saveAndGet(page, noteId);
    const noMenu = await page.evaluate(() => !document.querySelector('#listMenu') && !document.querySelector('#mdTools .md-menu'));
    check('需求 1B：点「无序列表」直接插入（无二级菜单弹出）', noMenu && ulSaved === '- 第一段文字\n\n第二段文字\n', { noMenu, ulSaved });
    await page.click('#tbListGroup [data-md="ul"]');
    await page.waitForTimeout(320);
    const ulOff = await saveAndGet(page, noteId);
    check('需求 1B：再点一次取消无序列表', ulOff === '第一段文字\n\n第二段文字\n', ulOff);
    await page.click('#tbListGroup [data-md="ol"]');
    await page.waitForTimeout(320);
    const olSaved = await saveAndGet(page, noteId);
    check('需求 1B：点「有序列表」直接插入', olSaved === '1. 第一段文字\n\n第二段文字\n', olSaved);
    await page.click('#tbListGroup [data-md="task"]');
    await page.waitForTimeout(320);
    const taskSaved2 = await saveAndGet(page, noteId);
    check('需求 1B：点「任务列表」直接插入（- [ ]）', taskSaved2.startsWith('- [ ]') && taskSaved2.includes('第一段文字'), taskSaved2);
  }

  console.log('\n[19] 需求 3（方案 B 刷新靠标题）：树头刷新按钮');
  {
    await resetAndOpen(page, noteId, '刷新测试\n');
    const head = await page.evaluate(() => {
      const kids = [...document.querySelector('.tree-head').children];
      const idOf = (e) => e.id || (e.classList.contains('grow') ? 'grow' : e.className || 'title');
      const btn = document.querySelector('#refreshTreeBtn');
      return {
        order: kids.map(idOf),
        title: btn?.title || '',
        aria: btn?.getAttribute('aria-label') || '',
        icon: btn?.querySelector('use')?.getAttribute('href') || '',
        foldTitle: document.querySelector('#foldAllBtn')?.title || '',
        unfoldTitle: document.querySelector('#unfoldAllBtn')?.title || '',
      };
    });
    const order = head.order;
    check(
      '需求 3B：树头布局「标题 ｜ 刷新 ｜ …… 收起全部 / 展开全部」',
      order.length === 5 &&
        order[0] === 'title' &&
        order[1] === 'refreshTreeBtn' &&
        order[2] === 'grow' &&
        order[3] === 'foldAllBtn' &&
        order[4] === 'unfoldAllBtn',
      order
    );
    check(
      '需求 3B：刷新按钮紧贴标题、在收起/展开全部左侧，title/aria 为「刷新目录」',
      head.title === '刷新目录' && head.aria === '刷新目录' && head.icon === '#i-refresh',
      head
    );
    check(
      '既有树头按钮保留（收起全部 / 展开全部）',
      head.foldTitle === '收起全部' && head.unfoldTitle === '展开全部'
    );

    // 刷新应真的重新拉取 /api/tree，并把新增笔记刷进树里
    const newNote = await page.evaluate(async () => {
      const r = await fetch('/api/notes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ dir: 'root/inbox', content: '# 刷新后出现\n\n正文\n', tags: [] }),
      });
      return (await r.json()).id;
    });
    await page.waitForTimeout(200);
    const treeBefore = await page.evaluate(() => document.querySelector('#tree').innerText);
    const treeReqBefore = reqUrls.filter((u) => u.includes('/api/tree')).length;
    await page.click('#refreshTreeBtn');
    await page.waitForTimeout(160);
    const spinning = await page.evaluate(() => document.querySelector('#refreshTreeBtn')?.classList.contains('spinning'));
    const spinningIcon = await page.evaluate(() => {
      const el = document.querySelector('#refreshTreeBtn use');
      return el ? getComputedStyle(el.closest('svg')).animationName : '';
    });
    check('需求 3：点刷新先转起来（图标旋转动画）', spinning === true && spinningIcon !== 'none', { spinning, spinningIcon });
    await page.waitForTimeout(1100);
    const treeReqAfter = reqUrls.filter((u) => u.includes('/api/tree')).length;
    const treeAfter = await page.evaluate(() => document.querySelector('#tree').innerText);
    const stillSpinning = await page.evaluate(() => document.querySelector('#refreshTreeBtn')?.classList.contains('spinning'));
    check('需求 3：约 700ms 后旋转停止', stillSpinning === false, stillSpinning);
    check('需求 3：重新拉取 /api/tree 并把新笔记刷进目录树', treeReqAfter > treeReqBefore && !treeBefore.includes('刷新后出现') && treeAfter.includes('刷新后出现'), {
      treeReqBefore,
      treeReqAfter,
    });
    check('需求 3：刷新完成给轻提示 Toast「目录已刷新」', (await toastText()).includes('目录已刷新'), await toastText());
    await page.evaluate(async (id) => fetch('/api/notes/' + id, { method: 'DELETE' }), newNote);
    await page.click('#refreshTreeBtn');
    await page.waitForTimeout(1200);
  }

  console.log('\n[20] 需求 5（方案 B 进度环 + 呼吸箭头）：按钮态轨迹 / 小面板 / 互斥 / 刷新恢复');
  {
    const os = require('os');
    const path = require('path');
    const bgDir = fs.mkdtempSync(path.join(os.tmpdir(), 'zfook-bg-'));
    const N = 320;
    const bgFiles = [];
    for (let i = 0; i < N; i++) {
      const p = path.join(bgDir, `bg${i}.md`);
      fs.writeFileSync(p, `# 后台${i}\n\n正文 ${i}\n`);
      bgFiles.push(p);
    }
    await resetAndOpen(page, noteId, '后台导入测试\n');
    // 记录按钮 data-phase 轨迹（upload → fly → bg → done → idle）
    await page.evaluate(() => {
      window.__phases = [];
      const btn = document.querySelector('#importBtn');
      const rec = () => {
        const p = btn.getAttribute('data-phase');
        if (window.__phases[window.__phases.length - 1] !== p) window.__phases.push(p);
      };
      rec();
      window.__phaseObs = new MutationObserver(rec);
      window.__phaseObs.observe(btn, { attributes: true, attributeFilter: ['data-phase'] });
    });

    await page.click('#importBtn');
    await page.waitForTimeout(150);
    await page.setInputFiles('#importDlg input[data-imp-file]', bgFiles);
    await waitUntil(async () => (await page.locator('#impPickedCount').innerText()).trim() === '320', 8000);
    check('已选 320 个文件（用于拉长后台任务，便于观察按钮态）', (await page.locator('#impPickedCount').innerText()).trim() === '320');
    await page.click('#impNext');

    // 飞入途中：弹窗已自动关闭、按钮仍是默认外观但通道已占用
    const flying = await waitUntil(async () => (await btnPhase()).phase === 'fly', 15000, 30);
    const flyState = await btnPhase();
    check('上传完成自动进入 fly（弹窗已关闭，按钮保持默认外观）', flying && flyState.state === 'idle' && !(await page.locator('#importOverlay.open').isVisible()), flyState);

    // 进入后台
    await waitUntil(async () => (await btnPhase()).phase === 'bg', 8000, 30);
    const bgState = await btnPhase();
    const bgBubble = ((await page.locator('#impBubble').textContent()) || '').trim();
    check(
      '按钮进入后台导入中态（data-state=bg / 方案 B 进度环 + 呼吸箭头）',
      bgState.state === 'bg' && bgState.variant === 'B' && bgState.title.includes('后台导入中'),
      bgState
    );
    check('转入后台气泡「已转入后台，在这里查看」', bgBubble.includes('已转入后台，在这里查看'), bgBubble);
    const btnVisual = await page.evaluate(() => {
      const btn = document.querySelector('#importBtn');
      const ring = btn.querySelector('.imp-ring');
      const breathe = btn.querySelector('.imp-breathe');
      return {
        ring: !!ring,
        ringMask: ring ? getComputedStyle(ring, '::after').webkitMaskImage || getComputedStyle(ring, '::after').maskImage : '',
        breathe: !!breathe,
        breatheAnim: breathe ? getComputedStyle(breathe).animationName : '',
        p: btn.style.getPropertyValue('--p'),
      };
    });
    check(
      '方案 B 视觉：conic 进度环 + 箭头呼吸动画',
      btnVisual.ring && btnVisual.breathe && btnVisual.breatheAnim !== 'none' && btnVisual.ringMask && btnVisual.ringMask !== 'none',
      btnVisual
    );

    // 小面板：点导入按钮开关
    await page.click('#importBtn');
    await page.waitForTimeout(280);
    const panel = await page.evaluate(() => {
      const el = document.querySelector('#impPanel');
      const cs = el ? getComputedStyle(el) : null;
      const bar = el?.querySelector('.p-bar i');
      return {
        visible: !!el && cs.visibility === 'visible' && cs.opacity === '1',
        pct: (el?.querySelector('#impPanelPct')?.textContent || '').trim(),
        meta: (el?.querySelector('#impPanelMeta')?.textContent || '').trim(),
        count: (el?.querySelector('#impPanelCount')?.textContent || '').trim(),
        barW: bar ? bar.style.width : '',
        cancel: !!el?.querySelector('#impPanelCancel'),
        tip: (el?.querySelector('.p-tip')?.textContent || '').trim(),
      };
    });
    check(
      '点导入按钮（后台中）打开小面板：进度% + 进度条 + 目标目录/阶段 + 文件数 + 取消任务',
      panel.visible && /^\d+%$/.test(panel.pct) && panel.meta.includes('根目录 ·') && panel.count.includes('共 320 个文件') && panel.cancel && /^\d+%$/.test(panel.barW) && panel.tip.includes('同时仅 1 个任务'),
      panel
    );
    await page.click('#importBtn');
    await page.waitForTimeout(260);
    check('再点导入按钮收起小面板', (await page.evaluate(() => getComputedStyle(document.querySelector('#impPanel')).visibility)) === 'hidden');

    // 互斥（前端）：后台任务期间目录右键「导入到此处…」被挡下，不会开启新导入、不替换当前任务
    const jobBefore = await page.evaluate(() => localStorage.getItem('zfook.import.job') || '');
    await page.click('.tree-dir[data-dir="root/inbox"]', { button: 'right' });
    await page.waitForTimeout(180);
    await page.click('#noteCtx [data-act="import"]');
    await page.waitForTimeout(260);
    const blockInfo = await page.evaluate(() => ({
      dialogOpen: !!document.querySelector('#importOverlay.open'),
      attn: document.querySelector('#importBtn').classList.contains('attn'),
      job: localStorage.getItem('zfook.import.job') || '',
      phase: document.querySelector('#importBtn').dataset.phase,
    }));
    check(
      '互斥：已有后台导入任务时任何入口都不得开启新导入（toast + 按钮脉冲 + 任务不被替换）',
      blockInfo.dialogOpen === false &&
        blockInfo.attn === true &&
        blockInfo.job === jobBefore &&
        blockInfo.job.length > 0 &&
        blockInfo.phase === 'bg' &&
        (await toastText()).includes('已有后台导入任务在进行中，同一时间只支持一个'),
      { blockInfo, toast: await toastText(), jobBefore }
    );

    // 互斥（服务端）：绕过前端直接发第二个任务 → 409 import_busy
    // 用 Node 侧的 fetch 打真实服务（不走页面请求，避免浏览器为 409 记控制台错误）
    const conflictFd = new FormData();
    conflictFd.append('paths', 'x.md');
    conflictFd.append('files', new Blob(['# 第二个任务\n\n正文\n'], { type: 'text/markdown' }), 'x.md');
    conflictFd.append('targetDir', 'root/inbox');
    conflictFd.append('conflict', 'rename');
    const conflictRes = await fetch(BASE + '/api/import/jobs', { method: 'POST', body: conflictFd });
    let conflictBody = null;
    try {
      conflictBody = await conflictRes.json();
    } catch {
      conflictBody = null;
    }
    check(
      '互斥（服务端）：已有活跃任务时 POST /api/import/jobs 返回 409 + import_busy',
      conflictRes.status === 409 &&
        conflictBody?.error?.code === 'import_busy' &&
        String(conflictBody?.error?.message || '').includes('同一时间只支持一个'),
      { status: conflictRes.status, body: conflictBody }
    );

    // 刷新页面之前先记下按钮 data-phase 轨迹（upload → fly → bg）
    const traj = await page.evaluate(() => window.__phases || []);
    check(
      'data-phase 轨迹：upload → fly → bg（上传完成后自动转后台）',
      traj.indexOf('upload') >= 0 && traj.indexOf('fly') > traj.indexOf('upload') && traj.indexOf('bg') > traj.indexOf('fly'),
      traj
    );

    // 这一批后台任务等它自己跑完：完成后自动刷新目录树 + 展开目标目录，然后静默回 idle
    const bgDone = await waitUntil(async () => (await btnPhase()).state === 'done', 30000, 40);
    const bgTree = await waitUntil(
      async () =>
        await page.evaluate(() => {
          const t = document.querySelector('#tree').innerText;
          const open = document.querySelector('.tree-dir[data-dir="root/导入"] .caret')?.getAttribute('aria-expanded');
          return t.includes('后台0') && t.includes('后台319') && open === 'true';
        }),
      15000
    );
    check('后台任务完成后自动刷新目录树并展开目标目录（无需确认）', bgDone && bgTree);
    // 完成后 1.9s 静默回默认箭头（data-phase -> idle）
    const backToIdle = await waitUntil(async () => (await btnPhase()).phase === 'idle', 8000, 40);
    const idleState = await btnPhase();
    check('完成态约 1.9s 后静默回默认箭头（data-phase=idle / data-state=idle）', backToIdle && idleState.state === 'idle', idleState);

    // ---- 刷新页面恢复：新起一个更长的任务，进后台后立刻刷新页面 ----
    const N2 = 420;
    const bgFiles2 = [];
    for (let i = 0; i < N2; i++) {
      const p = path.join(bgDir, `re${i}.md`);
      fs.writeFileSync(p, `# 恢复${i}\n\n正文 ${i}\n`);
      bgFiles2.push(p);
    }
    await page.click('#importBtn');
    await page.waitForTimeout(150);
    await page.setInputFiles('#importDlg input[data-imp-file]', bgFiles2);
    await waitUntil(async () => (await page.locator('#impPickedCount').innerText()).trim() === String(N2), 8000);
    await page.click('#impNext');
    await waitUntil(async () => (await btnPhase()).phase === 'bg', 20000, 30);
    const jobIdInLs = await page.evaluate(() => localStorage.getItem('zfook.import.job') || '');
    check('后台任务号写入 localStorage（刷新后据此恢复）', jobIdInLs.length >= 16, jobIdInLs);
    await page.reload({ waitUntil: 'domcontentloaded' });
    const restored = await waitUntil(async () => (await btnPhase()).phase === 'bg', 6000, 40);
    const restoredState = await btnPhase();
    check('刷新页面后自动恢复按钮后台态并继续轮询（不弹窗卡住）', restored && restoredState.state === 'bg', restoredState);
    // 恢复后依旧会跑到完成：自动刷新目录树 + 展开目标目录
    const resDone = await waitUntil(async () => (await btnPhase()).state === 'done', 40000, 40);
    const resTree = await waitUntil(
      async () =>
        await page.evaluate(() => {
          const t = document.querySelector('#tree').innerText;
          const open = document.querySelector('.tree-dir[data-dir="root/导入"] .caret')?.getAttribute('aria-expanded');
          return t.includes('恢复0') && t.includes('恢复419') && open === 'true';
        }),
      20000
    );
    check('刷新恢复的任务完成后同样自动刷新目录并展开目标目录', resDone && resTree);
    await waitUntil(async () => (await btnPhase()).phase === 'idle', 8000, 40);
    fs.rmSync(bgDir, { recursive: true, force: true });
  }

  await resetAndOpen(page, noteId, BASE_MD);

  check('全程无控制台错误 / 4xx / 5xx', errors.length === 0, [...new Set(errors)].slice(0, 8));

  console.log(`\n结果：${passed} 通过，${failed} 失败`);
  await browser.close();
  process.exit(failed ? 1 : 0);
}

main().catch((e) => {
  console.error(e);
  process.exit(1);
});
