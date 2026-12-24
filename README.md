# zfook · 泽波笔记

**简体中文** | [English](README.en.md)

**把复杂笔记，降维成一页纸。**

单用户 · 纯 Markdown 落盘 · 极简速记 · Docker 自托管

## 这是什么

一个只给自己用的笔记工具。没有数据库里的黑盒，没有会员体系，没有云同步绑架 ——
你写的每一篇笔记就是一个 `.md` 文件，躺在你挂载的目录里，随时能 `git` 版本化，
也能直接用 Obsidian 或 VSCode 打开。

## 名字

- **泽波笔记**（zé bō bǐ jì）—— 中文名不变。`z` 落「泽」，`foil` 落「波」，读音能互相喊出来；
  「泽」取浸润、润色的意思 —— 复杂的先被润开，再被压薄。
- **zfook** —— 把 `zfoilbook` 压成五个字母：`z` + `f`（foil）+ `ook`（book）。品牌与代码标识统一用 `zfook`（module、镜像、CLI、环境变量）。

## 特性（v0.2.2）

- [x] 打开即写，每 5 分钟自动保存（可配 1/5/10/30），光标离开编辑器 / 切后台 / `Ctrl+S` 即存
- [x] 可点击的保存按钮：显示已保存 / 保存 / 保存中 / 空笔记状态，兼顾手机端手动保存
- [x] **独立标题栏**：编辑区元信息行内可直接改标题；新建时标题为空，保存时若标题仍为空则取正文首个非空行（剥掉 Markdown 标记）的前 30 个字符作为标题；浏览器标签页标题显示「笔记标题 · 泽波笔记」
- [x] 左侧分级目录树，支持拖动排序与跨目录整理（笔记、目录都能拖）；目录行 `+` 就地在目录下新建子目录；目录右键菜单支持新建子目录 / 重命名（就地输入） / 删除（仅空目录可删，`inbox` / `notes` 根目录不可改删）；树头两个图标按钮一键收起 / 展开全部
- [x] `Ctrl+E` 切**源码模式**：等宽纯文本直接编辑 Markdown 原文（带行号），再切回 Vditor IR
- [x] 笔记右键菜单：复制（当前目录生成带 ` - 复制` 后缀的副本）、删除（直接进回收站）
- [x] 空笔记不落盘（切走即丢）
- [x] 删除进回收站，保留 30 天可恢复
- [x] `#标签` 自动解析与筛选
- [x] 全文搜索（Ctrl/Cmd + K）
- [x] 工具条二级菜单：标题可选 1~5 级；列表按钮下拉无序 / 有序 / 任务列表（任务项在编辑器中渲染为复选框）；表格以 8×8 网格菜单选择行列（悬停预览、拖动松手、常用尺寸预设）
- [x] 图片工具按钮可直接从相册 / 文件选择器选图插入（自动另起一行），粘贴截图同样自动落 `attachments/`
- [x] 深色 / 浅色 / 自动（跟随系统）主题
- [x] 右上角打印按钮，按打印版式输出当前笔记
- [x] 顶栏导出菜单（新建右边的下载箭头）：导出 Markdown（`.md`，直接下载当前笔记原文，文件名 = 清洗后的笔记标题）或 PDF（`.pdf`，由后台把 Markdown 排成 A4 文档后直接下载，支持任务列表复选框绘制；文件名 = 清洗后的笔记标题，不弹打印对话框）
- [x] **导入笔记**：侧栏顶部的导入按钮（或命令面板输入「导入」、目录右键「导入到此处…」）打开三步向导——选择（连同目标目录 / 重名策略 / 是否保留目录结构与时间一起选好）→ 处理 → 完成。**上传即后台处理**：文件传完就有任务号，服务端慢慢解析并**自动写入笔记**——关掉弹窗、刷新页面或断网都不影响，回到导入弹窗就能看到进度、结果并一键撤销（移入回收站）；任务结束后自动清理中间文件。**不用先选格式**：统一选择文件 / 文件夹或整文件夹拖入，按扩展名自动识别并匹配解析方式。支持 OneNote（`.one` / `.onepkg`——整本笔记本包与单分区包都行，每页一篇笔记、节名变子目录、待办标记转任务列表、图片收进 `attachments/`）、Markdown（保留原文 / front matter 的 title 与 tags / 相对路径图片）、TXT（自动识别 UTF-8 / GB18030，空行分段、段内换行保留为硬换行）；可多选、多种格式混选，每文件一篇不合并；重名默认自动加序号 `(2)` 或跳过；可保留原文件时间
- [x] 单容器，一条 docker 命令起来

## 界面地图

![UI 地图：带编号标注的主界面](docs/screenshots/ui-map.png)

桌面端一屏只做两件事：左边管目录，右边写正文；其余能力都收进浮层。

- **1 侧栏顶部**：品牌与设置入口（也可 `Ctrl/Cmd + ,` 打开设置）。
- **2 筛选笔记**：输入即按标题与正文过滤目录树。
- **3 新建笔记**：落在当前选中目录（快捷键 `N`）。
- **4 目录树**：分级目录可折叠、拖拽排序与跨目录移动；目录行 `+` 在该目录下就地新建子目录（输入框里可用 `/` 分层）；目录行右键可新建子目录 / 重命名 / 删除（仅空目录）；树头两个图标按钮「收起全部 / 展开全部」；笔记行右键可复制 / 删除。
- **5 标签云**：`#标签` 自动解析，点击筛选、再点取消。
- **6 顶栏**：`[=]` 目录开关 · Markdown 工具条（加粗、斜体、标题 1~5 级、引用、无序/有序列表、代码、链接、图片、表格）· 保存按钮（已保存 / 保存 / 保存中… / 空笔记）· 新建、导出（Markdown / PDF）、打印、源码模式、移入回收站；回收站视图下换成「返回笔记」。
- **7 元信息**：所在目录（点击弹出「移动到」）、创建时间、字数。
- **8 标签编辑**：给当前笔记增删标签。
- **9 正文编辑区**：Vditor IR 即时渲染，`Ctrl+E` 切源码模式（纯文本编辑，等宽字体 + 行号）。
- **10 提示栏**：常用快捷键提示。

桌面端宽度 ≤880px 时侧栏收成左侧抽屉，由顶栏 `[=]` 打开：

| 主界面（无标注） | 手机端编辑 | 手机端侧栏抽屉 |
| --- | --- | --- |
| <img src="docs/screenshots/main.png" width="440"> | <img src="docs/screenshots/mobile.png" width="170"> | <img src="docs/screenshots/mobile-rail.png" width="170"> |

浮层与弹层：

| 截图 | 浮层 · 打开方式 · 内容 |
| --- | --- |
| <img src="docs/screenshots/palette.png" width="440"> | **搜索与命令面板** · `Ctrl/Cmd + K`<br>全文搜索（最多 6 条）、匹配的标签、按输入直接新建；空输入时显示最近 5 篇 + 新建笔记 / 新建目录 / 打开回收站 / 打开设置 / 切换深浅色 |
| <img src="docs/screenshots/settings.png" width="440"> | **设置** · 侧栏 ⚙ 或 `Ctrl/Cmd + ,`<br>外观（自动 / 深色 / 浅色）、自动保存间隔（1 / 5 / 10 / 30 分）、回收站入口（带数量）、关于与快捷键 |
| <img src="docs/screenshots/table-menu.png" width="440"> | **表格尺寸菜单** · 工具条表格按钮<br>8×8 网格（悬停预览、按住拖动选择）、常用尺寸 2×2 / 3×3 / 4×4 / 6×4 |
| <img src="docs/screenshots/context-menu.png" width="440"> | **笔记右键菜单** · 目录树里的笔记行右键<br>复制（同目录生成 ` - 复制` 副本）、删除（直接进回收站，Toast 可撤销） |
| <img src="docs/screenshots/trash.png" width="440"> | **回收站视图** · 设置 → 回收站<br>占用主区，30 天内可恢复或彻底删除（彻底删除需二次确认） |

其他浮层：标题级别菜单（工具条 `H`，一至五级标题与正文）、导出菜单（顶栏下载箭头：`.md` 直接下载原文 / `.pdf` 由后台生成 PDF 文件后直接下载）、移动到目录（编辑区目录按钮，含新建目录…）、关于与快捷键（设置 → 关于与快捷键）、确认框、轻提示 Toast、打印视图（顶栏打印按钮，只输出当前笔记）。

## 快速开始

```bash
docker run -d --name zfook -p 8080:8080 \
  -v /path/to/notes:/data \
  -e TZ=Asia/Shanghai \
  zfook:0.2.2
```

浏览器打开 http://localhost:8080 。

> 镜像由发版流水线推送到 GHCR（`ghcr.io/tt22yui/zfook`）和阿里云 ACR
> （`crpi-9sbtevs7seg2xgt4.cn-shanghai.personal.cr.aliyuncs.com/nologin/zfook`）。
> 国内网络拉不动 ghcr.io 时，把上面的镜像名换成 ACR 地址即可（标签同样支持 `latest` / `0.1` / 完整版本号）。

> ⚠️ **没有登录页，默认谁都能访问。** 只在自己内网 / 本机跑没问题；
> 要暴露到公网，必须先在反代上加 Basic Auth（Caddy `basicauth` / Nginx `auth_basic`），
> 否则等于把笔记目录公开。

## 本地开发

```bash
# 后端（Go module 在 server/）
cd server && go run .          # 默认 :8080，数据目录 ./data

# 前端（另开终端；Vite 代理 /api、/attachments 到 :8080）
cd web && npm install && npm run dev
```

构建：`cd web && npm run build`（会把产物同步到 `server/web/dist` 供 `go:embed`）。

> 新鲜 clone 里没有 `server/web/dist`，此时 `go vet` / `go test` 会报
> `pattern all:web/dist: no matching files found`。先跑一次前端构建即可（CI 里用占位文件绕过）。

OneNote 导入依赖 [one2html](https://github.com/msiemens/one2html) 命令行（Docker 镜像里已内置）；从源码运行时需要本机装好它，或用 `ZFOOK_ONE2HTML` 指向可执行文件：

```bash
cargo install --locked --no-default-features --features bin,onepkg one2html --version 2.0.1
```

端到端验收：先起一个指向临时数据目录的服务，再 `cd web && npm run test:e2e`（见 `web/tests/e2e.cjs` 头部说明）。

## 数据目录

```
/data
├── notes/          所有笔记，扁平存放：<雪花ID>.md
├── dirs.json       目录树、目录/笔记顺序、回收站归属的清单
├── attachments/    图片
├── .trash/         回收站（<雪花ID>.md），30 天后自动清
├── .imports/       导入任务目录（每个任务一个 <任务号>/，结束后只留很小的 job.json，24 小时后自动清）
└── .index.db       FTS5 索引，可删可重建
```

## 状态

**v0.2.2 已实现**：Go 后端（`server/`，SQLite FTS5 索引）+ Vue3 / Vditor IR 前端（`web/`）+
多阶段 `Dockerfile` / `docker-compose.yml`。

> 编辑器回写会经 Lute 规范化（连续空行折叠、表格重排、末尾补换行、尾空格硬换行会丢），
> 需要分段请空一行。每篇笔记的正文都是纯 Markdown `.md` 文件；目录树与自定义顺序记在
> `dirs.json`（缺失或损坏时启动会按笔记自动重建）。
>
> 导出 PDF 走 `POST /api/export/pdf`：后台把 Markdown 排成 A4 文档（`server/pdf`，内嵌
> 思源黑体 NotoSansSC，图片只读本地 `attachments/`），直接下载 `.pdf`，不弹打印对话框。
> 正文里的 emoji 会按 Twemoji 位图原样贴进 PDF（不联网、资源内嵌）。

## License

[Apache License 2.0](LICENSE)

### 第三方资源

- 思源黑体 Noto Sans SC（`server/pdf/fonts/`）：SIL Open Font License 1.1，见
  `server/pdf/fonts/OFL.txt`。
- Twemoji 图形（`server/pdf/emoji/`，用于在 PDF 里渲染 emoji）：Copyright 2020 Twitter, Inc
  and other contributors，图形按 **CC-BY 4.0** 授权，见 `server/pdf/emoji/LICENSE-GRAPHICS`。
