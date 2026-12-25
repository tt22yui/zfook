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
 * 网络层不请求 /api/tags、/api/tree 不带 tag=、老 .ui.json 的 tag 字段不再被写回）。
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

async function selectOffsets(page, from, to) {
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
  await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: id, dir: 'inbox', tag: null });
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
    // 方案 B：无序 / 有序 / 任务收进「列表」二级菜单
    await page.click('.tb[data-md="list"]');
    await page.waitForTimeout(180);
    await page.click(`#listMenu [data-kind="${action}"]`);
    await page.waitForTimeout(300);
  } else if (action) {
    await page.click(`.tb[data-md="${action}"]`);
    await page.waitForTimeout(300);
  }
  const selAction = await page.evaluate(() => getSelection().toString());
  if (again) {
    if (action === 'ul' || action === 'ol' || action === 'task') {
      await page.click('.tb[data-md="list"]');
      await page.waitForTimeout(180);
      await page.click(`#listMenu [data-kind="${action}"]`);
    } else {
      await page.click(`.tb[data-md="${action}"]`);
    }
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
            body: JSON.stringify({ dir: 'inbox', content: md, tags: [] }),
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
  await toolbarCase(page, noteId, '无序列表（列表菜单）', { from: 0, to: 0, action: 'ul', expect: '- 第一段文字\n\n第二段文字\n' });
  await toolbarCase(page, noteId, '有序列表（列表菜单）', { from: 0, to: 0, action: 'ol', expect: '1. 第一段文字\n\n第二段文字\n' });
  // Lute 重新序列化任务项时会在 [ ] 后保留两个空格，落盘内容以 Lute 输出为准
  await toolbarCase(page, noteId, '任务列表（列表菜单）', { from: 0, to: 0, action: 'task', expect: '- [ ]  第一段文字\n\n第二段文字\n' });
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
  check('保存状态是可点击按钮且初始为「已保存」', saveBtn0.tag === 'BUTTON' && saveBtn0.state === 'saved' && saveBtn0.text === '已保存', saveBtn0);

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
        body: JSON.stringify({ dir: 'inbox', content: '待彻底删除\n', tags: [] }),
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
  const delDir = 'inbox';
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
    const roots = (await (await fetch('/api/tree')).json()).roots;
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
  await page.hover('.tree-dir[data-dir="notes"]');
  await page.click('.tree-dir[data-dir="notes"] .row-add');
  await page.waitForTimeout(300);
  const rowAdd = await page.evaluate(() => {
    const i = document.querySelector('.newdir-input');
    const add = document.querySelector('.tree-dir[data-dir="notes"] .row-add');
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
      rowAdd.parent === 'notes' &&
      rowAdd.placeholder === '子目录名，可用 / 分层' &&
      rowAdd.title === '新建子目录' &&
      rowAdd.aria === '在 notes 下新建子目录',
    rowAdd
  );
  await page.keyboard.type('不该建');
  await page.keyboard.press('Escape');
  await page.waitForTimeout(400);
  const escCancel = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).roots;
    const notes = roots.find((r) => r.path === 'notes');
    return { input: !!document.querySelector('.newdir-input'), dirs: notes.dirs.map((d) => d.path) };
  });
  check('子目录输入行 Esc 取消，不创建目录', !escCancel.input && !escCancel.dirs.includes('notes/不该建'), escCancel);

  // Enter 确认：支持 a/b 嵌套（点 inbox 的 + 输入 测试目录/子 → inbox/测试目录/子）
  await page.hover('.tree-dir[data-dir="inbox"]');
  await page.click('.tree-dir[data-dir="inbox"] .row-add');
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
    const roots = (await (await fetch('/api/tree')).json()).roots;
    const inbox = roots.find((r) => r.path === 'inbox');
    const a = inbox.dirs.find((d) => d.path === 'inbox/测试目录');
    return {
      hasParent: !!a,
      hasChild: !!a && a.dirs.some((d) => d.path === 'inbox/测试目录/子'),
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
    const roots = (await (await fetch('/api/tree')).json()).roots;
    const out = [];
    const walk = (list) => list.forEach((n) => { out.push(n.path); walk(n.dirs); });
    walk(roots);
    return out;
  });
  check(
    '顶部输入框在当前目录（prefs.dir）下建出目录',
    cmdDirs.includes('inbox/测试目录/子/命令建'),
    cmdDirs
  );

  await resetAndOpen(page, noteId, '移动测试\n');
  await page.click('#dirPick');
  await page.waitForTimeout(300);
  await page.click('#dirPop .pop-item[data-dir="inbox/测试目录/子"]');
  await page.waitForTimeout(800);
  const stSame = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).status, noteId);
  const movedNote = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).json(), noteId);
  check(
    '移动笔记后 id 不变、dir 跟随目录',
    stSame === 200 && movedNote.dir === 'inbox/测试目录/子',
    { stSame, dir: movedNote.dir }
  );
  await page.evaluate(
    (id) =>
      fetch('/api/notes/move', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ id, dir: 'inbox', index: 0 }),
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
        body: JSON.stringify({ dir: 'inbox', content, tags: [] }),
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
      const roots = (await (await fetch('/api/tree')).json()).roots;
      return roots.find((r) => r.path === 'inbox').notes.map((n) => n.id);
    });
  let order = await inboxIds();
  check('新笔记落在目录顶部', order[0] === dragIds.b && order[1] === dragIds.a, order);
  // 把「甲」拖到「乙」上半部分 → 甲排到乙前面
  await synthDrag(page, `.tree-note[data-id="${dragIds.a}"]`, `.tree-note[data-id="${dragIds.b}"]`, 'before');
  order = await inboxIds();
  check('拖拽笔记同目录重排', order[0] === dragIds.a && order[1] === dragIds.b, order);
  // 把「甲」拖进 测试目录/子（拖到目录行中部）
  await synthDrag(page, `.tree-note[data-id="${dragIds.a}"]`, `.tree-dir[data-dir="inbox/测试目录/子"]`, 'into');
  const afterDrop = await page.evaluate(async (id) => (await fetch('/api/notes/' + id)).json(), dragIds.a);
  check('拖拽笔记跨目录移动', afterDrop.dir === 'inbox/测试目录/子', afterDrop.dir);
  // 把子目录拖到 notes 顶层（跨父移动）
  await synthDrag(page, `.tree-dir[data-dir="inbox/测试目录/子"]`, `.tree-dir[data-dir="notes"]`, 'into');
  const dirMoved = await page.evaluate(async () => {
    const roots = (await (await fetch('/api/tree')).json()).roots;
    const notesRoot = roots.find((r) => r.path === 'notes');
    return notesRoot.dirs.map((d) => d.path);
  });
  check('拖拽目录跨父移动', dirMoved.includes('notes/子'), dirMoved);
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
  const emptyDir = 'inbox/空拖目录';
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
      body: JSON.stringify({ dir: 'notes', content: '拖入测试笔记\n', tags: [] }),
    });
    return (await r.json()).id;
  });
  await page.reload({ waitUntil: 'networkidle' });
  await page.waitForTimeout(600);
  const emptySlot = await page.evaluate(() => {
    const slot = document.querySelector('.tree-empty-slot[data-empty-dir="inbox/空拖目录"]');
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
  await synthDrag(page, `.tree-note[data-id="${emptyNoteId}"]`, '.tree-empty-slot[data-empty-dir="inbox/空拖目录"]', 'into');
  const droppedDir = await page.evaluate(
    async (id) => (await (await fetch('/api/notes/' + id)).json()).dir,
    emptyNoteId
  );
  check('笔记拖进空目录仍然生效', droppedDir === 'inbox/空拖目录', droppedDir);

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
    await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: noteId, dir: 'inbox', tag: '旧标签' });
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
      body: JSON.stringify({ dir: 'inbox', content: '右键原笔记\n\n正文\n', tags: [] }),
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
    const roots = (await (await fetch('/api/tree')).json()).roots;
    const inbox = roots.find((r) => r.path === 'inbox');
    const hit = inbox.notes.find((n) => n.id !== srcId && n.title.startsWith('右键原笔记') && n.title.endsWith('- 复制'));
    if (!hit) return null;
    const body = await (await fetch('/api/notes/' + hit.id)).json();
    return { id: hit.id, dir: hit.dir, title: hit.title, content: body.content };
  }, ctxNote.id);
  check(
    '复制：同目录生成标题带“- 复制”后缀的笔记',
    !!copied && copied.dir === 'inbox' && copied.title === '右键原笔记 - 复制' && copied.content.startsWith('右键原笔记 - 复制\n\n正文'),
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
      const roots = (await (await fetch('/api/tree')).json()).roots;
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
    const roots = (await (await fetch('/api/tree')).json()).roots;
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
      body: JSON.stringify({ dir: 'inbox', content: '# 非法: 标题/测试? 计划\n\n正文\n', tags: [] }),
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
  await uiPut(page, { theme: 'dark', autosaveMin: 5, collapsed: {}, selected: noteId, dir: 'inbox', tag: null });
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

  // 任务列表：列表二级菜单选任务列表 → 编辑器渲染 checkbox，落盘为 - [ ]
  await resetAndOpen(page, noteId, BASE_MD);
  await selectOffsets(page, 0, 0);
  await page.click('.tb[data-md="list"]');
  await page.waitForTimeout(180);
  const listMenuInfo = await page.evaluate(() => ({
    open: !!document.querySelector('#listMenu'),
    kinds: [...document.querySelectorAll('#listMenu [data-kind]')].map((e) => e.dataset.kind),
  }));
  check('列表按钮：二级菜单含无序 / 有序 / 任务三项', listMenuInfo.open && listMenuInfo.kinds.join(',') === 'ul,ol,task', listMenuInfo);
  await page.click('#listMenu [data-kind="task"]');
  await page.waitForTimeout(350);
  const taskRendered = await page.evaluate(() => !!document.querySelector('#edVditor li.vditor-task input[type="checkbox"]'));
  const taskSaved = await saveAndGet(page, noteId);
  check('任务列表：编辑器渲染 checkbox 且 Markdown 落盘为 - [ ]', taskRendered && taskSaved === '- [ ]  第一段文字\n\n第二段文字\n', { taskRendered, taskSaved });

  // 目录右键菜单：重命名（就地输入）/ 根目录置灰 / 空目录删除二次确认
  const e2eDir = 'inbox/e2e重命名目录';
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
      (await page.locator('.tree-dir[data-dir="inbox/e2e改名目录"]').count()) === 1 &&
      (await page.locator(dirRowSel).count()) === 0
  );
  check(
    '目录重命名：目录树路径同步更新',
    (await page.locator('.tree-dir[data-dir="inbox/e2e改名目录"]').count()) === 1 && (await page.locator(dirRowSel).count()) === 0
  );
  await page.click('.tree-dir[data-dir="inbox"]', { button: 'right' });
  await page.waitForTimeout(200);
  const rootMenu = await page.evaluate(() =>
    [...document.querySelectorAll('#noteCtx .ctx-item')].map((b) => [b.dataset.act, !!b.disabled])
  );
  check('根目录右键：重命名 / 删除置灰不可用', JSON.stringify(rootMenu) === JSON.stringify([['new-subdir', false], ['rename', true], ['import', false], ['delete', true]]), rootMenu);
  await page.keyboard.press('Escape');
  await page.waitForTimeout(150);
  await page.click('.tree-dir[data-dir="inbox/e2e改名目录"]', { button: 'right' });
  await page.waitForTimeout(150);
  await page.click('#noteCtx [data-act="delete"]');
  await page.waitForTimeout(250);
  const confirmTxt = await page.evaluate(() => document.querySelector('#confirmText')?.textContent || '');
  check('删除空目录：二次确认文案含目录名', confirmTxt.includes('e2e改名目录'), confirmTxt);
  await page.click('#confirmYes');
  await waitUntil(async () => (await page.locator('.tree-dir[data-dir="inbox/e2e改名目录"]').count()) === 0);
  check('删除空目录：确认后目录从树中移除', (await page.locator('.tree-dir[data-dir="inbox/e2e改名目录"]').count()) === 0);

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

  // 新建草稿也默认锁定
  await page.click('#newBtnTop');
  await page.waitForTimeout(700);
  const m6 = await mob();
  check('手机端新建草稿同样默认锁定（不可输入、无「完成」按钮）', m6.ce === 'false' && m6.locked && !m6.doneBtn && !m6.activeInEditor, m6);

  // 放大回桌面宽度：行为恢复原样（可直接编辑、工具栏与源码按钮都在）
  await page.setViewportSize({ width: 1440, height: 900 });
  await resetAndOpen(page, noteId, BASE_MD);
  const d0 = await mob();
  check(
    '回到桌面宽度：工具栏 / 源码按钮恢复，编辑区可直接编辑（不再锁定）',
    d0.tools && d0.sourceBtn && d0.ce === 'true' && !d0.locked && !d0.doneBtn,
    d0
  );
  await page.locator('#edVditor .vditor-ir pre.vditor-reset').click();
  await page.keyboard.press('Control+End');
  await page.keyboard.type('Z');
  await page.waitForTimeout(300);
  check('桌面端仍可直接输入（B 方案不影响桌面）', (await mob()).text.includes('Z'));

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

  console.log('\n[16] 编辑器交互对齐主流：空行 / 空文档 / 失焦工具条 / 光标 / 表格 / 列表键盘');
  const putCaretInText = (text, offset) =>
    page.evaluate(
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
  const pickList = async (kind) => {
    await page.click('.tb[data-md="list"]');
    await page.waitForTimeout(150);
    await page.click(`#listMenu [data-kind="${kind}"]`);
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

  // [17] 导入笔记（Markdown / TXT）：上传即后台解析并自动落盘、断线恢复、重名策略、撤销
  console.log('\n[17] 导入笔记（OneNote / Markdown / TXT）');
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

    await page.click('#importBtn');
    await page.waitForTimeout(150);
    check('导入弹窗从侧栏按钮打开', await page.locator('#importOverlay.open').isVisible());
    check('未选文件时开始导入禁用', await page.locator('#impNext').isDisabled());
    await page.setInputFiles('#importDlg input[data-imp-file]', [path.join(impDir, 'a.md'), path.join(impDir, 'b.md'), path.join(impDir, 't.txt')]);
    await page.waitForTimeout(120);
    check('已选文件列出 3 个', (await page.locator('#impPickedList .imp-frow').count()) === 3);
    const chips = await page.locator('#importDlg .imp-chip').allInnerTexts();
    check('按扩展名自动识别格式（Markdown 2 / TXT 1）', chips.some((t) => t.includes('Markdown') && t.includes('2')) && chips.some((t) => t.includes('TXT') && t.includes('1')), chips);
    check(
      '第 1 步就给出导入选项（目标目录 / 重名策略 / 保留结构 / 保留时间）',
      (await page.locator('#impTarget').isVisible()) &&
        (await page.locator('#importDlg input[type="radio"][value="skip"]').isVisible()) &&
        (await page.locator('#importDlg input[type="checkbox"]').count()) === 2
    );
    check('第 1 步主按钮文案为「开始导入」', (await page.locator('#impNext').innerText()).trim() === '开始导入');
    await page.click('#impNext');
    // 上传完即在后台解析并自动落盘，这里直接等进入第 3 步结果页
    await page.waitForSelector('#impResultList', { timeout: 30000 });
    await page.waitForTimeout(250);
    const doneText = (await page.locator('#impDoneSummary').innerText()).replace(/\s+/g, ' ');
    check('后台自动导入完成 3 篇', doneText.includes('已导入 3 篇'), doneText);
    await page.click('#impDone');
    await page.waitForTimeout(400);
    const treeTxt = await page.locator('#tree').innerText();
    check('导入的笔记出现在目录树', treeTxt.includes('导入测试A') && treeTxt.includes('导入测试B') && treeTxt.includes('导入测试TXT'), treeTxt.slice(0, 200));
    const noteA = await apiGet(page, '/api/tree').then(async () => {
      const tree = await page.evaluate(() => fetch('/api/tree').then((r) => r.json()));
      const inbox = (tree.roots || []).find((r) => r.path === 'inbox');
      const hit = (inbox?.notes || []).find((n) => n.title === '导入测试A');
      return hit ? apiGet(page, '/api/notes/' + hit.id) : null;
    });
    check('Markdown front matter title/tags 保留', !!noteA && noteA.body?.title === '导入测试A' && (noteA.body?.tags || []).includes('导入') && noteA.body?.content?.includes('# 第一章'), noteA && noteA.body);

    // 再次导入同名 txt：重名策略选「跳过」
    await page.click('#importBtn');
    await page.waitForTimeout(180);
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 't.txt'));
    await page.waitForTimeout(100);
    await page.locator('#importDlg input[type="radio"][value="skip"]').check();
    await page.click('#impNext');
    await page.waitForSelector('#impResultList', { timeout: 30000 });
    await page.waitForTimeout(200);
    const skipText = (await page.locator('#impDoneSummary').innerText()).replace(/\s+/g, ' ');
    check('重名跳过：跳过 1 篇', skipText.includes('跳过 1 篇') && skipText.includes('已导入 0 篇'), skipText);
    check('跳过条目给出原因', (await page.locator('#impResultList').innerText()).includes('已存在同名笔记'));

    // 再导入一批（第 3 步 → 第 1 步），这次重名策略用「自动加序号」
    await page.click('#impAgain');
    await page.waitForTimeout(150);
    check(
      '再导入一批回到第 1 步（已选文件已清空）',
      (await page.locator('#impPick').isVisible()) && (await page.locator('#impNext').innerText()).trim() === '开始导入'
    );
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 't.txt'));
    await page.waitForTimeout(100);
    await page.locator('#importDlg input[type="radio"][value="rename"]').check();
    await page.click('#impNext');
    await page.waitForSelector('#impResultList', { timeout: 30000 });
    await page.waitForTimeout(200);
    check('导入后标题自动加序号', (await page.locator('#impResultList').innerText()).includes('导入测试TXT (2)'));
    await page.click('#impUndo');
    await page.waitForFunction(() => !document.querySelector('#tree').innerText.includes('导入测试TXT (2)'), null, { timeout: 10000 }).catch(() => {});
    check('撤销本次导入：笔记移入回收站', !(await page.locator('#tree').innerText()).includes('导入测试TXT (2)'));
    await page.click('#impDone');
    await page.waitForTimeout(150);

    // 断线恢复：上传后立刻关掉弹窗（任务在后台继续），再次打开不选文件也能看到任务与结果
    await page.click('#importBtn');
    await page.waitForTimeout(180);
    await page.setInputFiles('#importDlg input[data-imp-file]', path.join(impDir, 'a.md'));
    await page.waitForTimeout(100);
    await page.click('#impNext');
    await page.waitForTimeout(60);
    await page.click('.imp-x'); // 处理中允许关闭：关掉弹窗，任务继续
    await page.waitForTimeout(150);
    check('处理中可以直接关闭弹窗（后台继续）', !(await page.locator('#importOverlay.open').isVisible()));
    await page.click('#importBtn');
    await page.waitForSelector('#impProgress, #impResultList', { timeout: 30000 });
    const resumed = await page.locator('#importOverlay').isVisible();
    await page.waitForSelector('#impResultList', { timeout: 30000 });
    await page.waitForTimeout(250);
    const resumeText = (await page.locator('#impDoneSummary').innerText()).replace(/\s+/g, ' ');
    check('重新打开弹窗恢复显示任务结果（无需重新选文件）', resumed && resumeText.includes('已导入 1 篇'), resumeText);
    await page.waitForFunction(() => document.querySelector('#tree').innerText.includes('导入测试A (2)'), null, { timeout: 10000 }).catch(() => {});
    check('后台任务结束后新笔记进目录树', (await page.locator('#tree').innerText()).includes('导入测试A (2)'));
    await page.click('#impDone');
    await page.waitForTimeout(150);

    // 目录右键「导入到此处…」入口：打开弹窗并取消
    await page.click('.tree-dir[data-dir="inbox"]', { button: 'right' });
    await page.waitForTimeout(150);
    await page.click('#noteCtx [data-act="import"]');
    await page.waitForTimeout(250);
    check('目录右键入口打开导入弹窗', await page.locator('#importOverlay.open').isVisible());
    await page.click('#importDlg .imp-foot .plain-btn:not(.primary)');
    await page.waitForTimeout(150);
    check('取消后导入弹窗关闭', !(await page.locator('#importOverlay.open').isVisible()));
    fs.rmSync(impDir, { recursive: true, force: true });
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
