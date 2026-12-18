# mneme · Plan（旧名 rag-mcp-server，2026-12-18 改名）

> 最后更新：2026-12-10
> 状态：**设计定案，待实施**（工具面收敛 P0 与 record 层均未动工；本轮增补 §9 为对齐审计与优化 backlog，见文末）
> 基线：部署机 m64 运行 `b9fde9b`（2026-10-27 起，systemd 常驻）；本地/GitHub 为 `73cb033`（仅多本文档）。两机代码哈希一致（除 `config.yaml`），以 m64 部署版为运行真相。
> 配套计划：`TavernLab/plan.md`（agent 模式、记账 app、记账数据模型）

---

## 0. 现状与问题

### 0.1 当前工具面（16 个）

```
search_memory, store_memory, search_document, read_document, list_documents,
documents_import, get_chunk, update_memory, delete_memory, tag_tree,
collection_info, list_collections, set_collection_meta, delete_collection,
web_search, health_check
```

### 0.2 实测使用率

- TavernLab 实际只调用 **4 个**：`search_memory`、`store_memory`、`web_search`、`collection_info`。即 **该前端口径下 25% 使用率**，其余 12 个基本闲置。
- **⚠️ 2026-12-10 部署日志修正（全前端口径）**：m64 审计日志 `logs/rag-mcp.log`（2026-09-25 至 12-10 累计，含已下线的 `job_status` 等旧工具与 Qdrant 时代的错误条目，仅作量级参考）实际调用量：`search_memory` 1796、`get_chunk` **499**、`store_memory` 413、`collection_info` 307、`web_search` 136、`search_document` 93、`list_collections` 79、`read_document` 56、`health_check` 24、`update_memory` 23、`tag_tree` 15、`list_documents` 15、`delete_memory` 8，其余 ≤3。错误：`search_memory` 60（~3%）、`store_memory` 35（~8%）、`read_document` 14/70（~20%，多为 document not found）。
- 结论修正：§0.1 的膨胀问题只对 **TavernLab 的 agent 菜单** 成立；全量口径下 `get_chunk`（「search → 按 ID 精确重读」链路第二常用）不是闲置工具，P0 收敛时**不得静默合并/下线它**（见 §2 修订）；`list_collections` 79 次亦非零调用，合并为参数时须保留兼容。

### 0.3 工具膨胀的代价

每个暴露给模型的工具都不免费：

- **占 system prompt token**：16 个 schema 在 16k 窗口里能吃掉 1–2k，直接挤占聊天/记忆预算。
- **污染选择**：工具越多，越容易挑错、乱调、编造参数。
- **扩大风险面**：每个写工具都是一个可能被误触的洞。

> 原则：**给模型看的菜单要小，能力不能丢。**

---

## 1. 目标：精简、高频、可组合

### 1.1 三条原则

1. **Agent 面 ≠ Admin 面。** 模型每轮要用的走 MCP；生命周期操作（建/删 collection、改 meta、批量导入、健康检查、schema 管理）归人/CLI/cron，不进模型菜单。
2. **一个动词，多种操作，靠参数区分。** 不要 `record_append` / `record_update` / `record_delete` 三件套；一个 `record_write`，靠每条记录的 `op`。不要 `record_aggregate` / `record_get` / `record_history` 三件套；一个 `record_query`，靠 `aggregate` / `id` / `history` 参数。
3. **可组合优先于可枚举。** 能用一个带参数的通用工具表达的，就不再开专用工具。

### 1.2 目标 surface（16 → 8，含新增 2 个）

**Agent 面（模型可见，≤ 8）：**

| 工具 | 状态 | 吸收 / 说明 |
|---|---|---|
| `search_memory` | 保留 | 核心语义召回 |
| `store_memory` | 保留 | 写记忆；纠正可用参数或 admin `update_memory` |
| `search_document` | 保留 | **吸收 `list_documents`**（空 query + `sort:"recent"`） |
| `read_document` | 保留 | 定位后精读（可接受 chunk_id，吸收 `get_chunk`） |
| `web_search` | 保留 | 独立能力 |
| `collection_info` | 保留 | **吸收 `list_collections` + `tag_tree`**（`include:"tags"`） |
| `record_write` | 🆕 | 结构化写：append / update / delete 靠 `op` |
| `record_query` | 🆕 | 结构化读：过滤 / 聚合 / 单条 / 历史，靠参数 |

**Admin / CLI 面（模型不可见）：** `delete_collection`、`set_collection_meta`、`documents_import`、`update_memory`、`delete_memory`、`health_check`、schema 管理。

---

## 2. 合并 / 降级映射

| 现在 | 处置 |
|---|---|
| `list_collections` | 并进 `collection_info(collection_id:"")`（TavernLab 已这么用） |
| `tag_tree` | 并进 `collection_info(include:"tags")` 或 `record_query` 的标签维度 |
| `delete_memory` | 并进 `update_memory(new_text:"")` 或 admin |
| `update_memory` | 降为 admin/UI（纠错是用户动作，不是每轮 agent 动作） |
| `health_check` | 挪到 HTTP `/health`，**MCP 里本就不该有它** |
| `documents_import` | admin / CLI（批量导入） |
| `set_collection_meta` / `delete_collection` | admin / CLI |
| `list_documents` | 并进 `search_document`（空 query + `sort:"recent"`） |
| `get_chunk` | **保留独立工具**（2026-12-10 修正：部署日志 499 次调用，是 search→精确重读的真实链路）。若未来并进 `read_document`，必须留兼容别名，不可静默下线 |

---

## 3. 新增：通用结构化记录层（`record_*`）

### 3.1 定位

现有两档能力已经很全：

- `search_memory` = **语义**（向量，模糊召回）
- `search_document` = **字面量**（ripgrep，精确字符串）

缺的是**第三档：结构化**（精确过滤 + 确定性聚合）。补齐后 =「语义 / 字面量 / 结构化」三档清晰分工。钱、蒸馏日记、习惯、健康、阅读日志……都是它的 collection。

### 3.2 复用而非新建

不要造新引擎，泛化已有件：

- **存储/窗口/rg 回退** ← `engine/docledger.go` 的 `docLedger`（按月追加 JSONL `.ledger/YYYY-MM.jsonl` + 内存窗口 + 超窗口用 rg）。泛化为 `engine/records.go`。
- **provenance/审计** ← `engine/history.go` 的 `HistoryEntry`（op/source/ok/error）。
- **更新/删除/标签** ← 现有 `update_memory`（supersedes、dry_run）、`tag_tree`（层级标签）的模型。
- **语义桥** ← `record_query` 可触发对指定字段的向量投影（调 `store_memory`），**只索引摘要，不向量化每条明细**。

**新增文件仅两个兄弟文件：** `engine/records.go` + `mcp/record_tools.go`（含测试 `engine/records_test.go`）。核心 fold/query/aggregate 写成纯函数、独立单测，**不碰 bm25 / embedding / fusion**。

### 3.3 通用信封（envelope）

```json
{"v":1,"id":"01J...","ts":"2026-11-03T...","op":"append|update|delete",
 "kind":"txn|diary|habit","data":{...typed...},
 "tags":["餐饮"],"source":"app|agent|ocr|distill","supersedes":null}
```

### 3.4 schema（声明式配置，不是工具）

```yaml
record:
  money:
    version: 1
    fields:
      occurred_at:   {type: ts}
      direction:     {type: enum, values: [in, out]}
      amount_minor:  {type: int}          # 整数最小单位，禁止 float
      currency:      {type: str}
      category:      {type: ref, ref: categories}
      merchant:      {type: str}
      note:          {type: text}
    indexes:   [occurred_at, category]
    searchable: [note, merchant]          # 可选：投影进向量的字段
  memory_diary:
    version: 1
    fields:
      occurred_at: {type: ts}
      session:     {type: str}
      kind:        {type: enum, values: [state, log]}
      text:        {type: text}
      tags:        {type: tag}
      source:      {type: str}
```

写入时按 schema 校验类型（`amount_minor` 非 int 直接拒绝）。schema 放配置，不占工具位。

### 3.5 `record_write`

```
record_write(collection, records[], source?)
```
- 每条：`{op:"append|update|delete", id?, data?, tags?}`。
- 批量、按 id 幂等；`update` 追加带 `supersedes` 的事件（不改历史）；`delete` 写墓碑。
- 校验类型；返回写成功的 id 列表。

### 3.6 `record_query`

一个读工具覆盖四种意图：

```
record_query(collection,
  where?, from?, to?, tags?, text_match?, order?, limit?,   # 默认：返回行
  aggregate?: {group_by?:[], metrics:[{field,op}]},          # 聚合：sum/count/min/max/avg
  id?,                                                       # 单条折叠状态
  history?: true)                                            # 该条全部事件
```
- 默认返回过滤后的行（确定性，不走向量）。
- 带 `aggregate` → Go 里精确计算，返回紧凑表格。
- 带 `id` → 单条当前状态；带 `history` → 事件流（审计/replay）。

**schema 不单独开工具**——写成配置，少一个工具、多一层强约束。

---

## 4. toolset 分层

不要「全开 / 全关」，用配置分档：

```yaml
mcp:
  toolsets:
    agent:
      - search_memory
      - store_memory
      - search_document
      - read_document
      - web_search
      - collection_info
      - record_write
      - record_query
    admin:
      - delete_collection
      - set_collection_meta
      - documents_import
      - update_memory
```

- TavernLab 的 agent 连 `agent` 档 → 模型只看到 8 个。
- WebUI / CLI / cron 连 `admin` 档 → 拿全量。
- 能力一个没丢，**模型的菜单变小**。
- MCP 没有 per-tool ACL，落地用「按配置注册子集」或 `/mcp` vs `/mcp/admin` 两条挂载。

---

## 5. 治理规则（防再度膨胀）

> **新工具只有在「本周真实会话会调用」时才进 agent 档；否则先做 CLI 命令。**

- 给每个工具记调用计数（复用 `history.go` 的日志底子）。
- **连续 N 天零调用的从 agent 档降级**，工具面自动收敛。

---

## 6. 分阶段

### P0 — 配置与收口
- 引入 `toolsets` 配置；按档注册工具子集。
- `health_check` 移到 HTTP；`list_collections` / `tag_tree` 并入 `collection_info`。

### P1 — record 层 MVP（只读不值钱，先打通写）
- `engine/records.go`：泛化 `docLedger` 的「按月 JSONL + 窗口 + rg 回退」为通用记录存储。
- `record_write` + `record_query`（先支持 append + 行查询 + 简单 aggregate）。
- schema 配置 + 类型校验（重点：money=整数）。

### P2 — 聚合与审计完善
- `record_query` 支持 `aggregate`(group_by/metrics)、`id`、`history`。
- `record_index`（可选向量投影，只索引摘要）——或作为 `record_query` 的参数。
- snapshot / compact 维护。

### P3 — 迁移与工具面收敛
- 蒸馏日记从 TavernLab 本地文件迁到 `memory_diary` collection（写穿缓存，见 TavernLab plan.md）。
- 记账 app 接入 `money` collection。
- 依使用计数把闲置工具降级到 admin/CLI。

---

## 7. 风险与护栏

| 风险 | 护栏 |
|---|---|
| MCP 变成 god-service（向量+文档+web+卡片+记录+财务） | record 层是干净兄弟包；业务规则留 app；纯函数可单测 |
| 与 bm25/embedding 耦合 | `engine/records` 不依赖检索内部，只做 fold/query/aggregate |
| 聚合类型错（钱算成 float） | schema 强制 `int`；写入校验；确定性计算 |
| 记录无限增长 | 月度文件 + snapshot + compact |
| 工具面又被加回来 | toolsets + 调用计数降级 + 「本周会被调用」准入规则 |
| 远端路径不可读 | `documents_import` 只读**服务端**路径；本机文件需经 `store_memory` 传文本（TavernLab 归档即如此） |
| 破坏现有向量/文档行为 | record 层新增、独立文件；不改 `search_memory`/`search_document` 代码路径 |

---

## 8. 一句话总结

**把 16+ 个工具收敛为「8 个 agent 工具 + 若干 admin 命令」**：核心为 `search_memory / store_memory / search_document / read_document / web_search / collection_info / record_write / record_query`。靠**参数复用**（op/aggregate/id/history）而非**堆工具**，靠 **toolset 分层** 把 admin 挡在模型菜单外。新增的 `record_*` 只在通用结构化层，服务钱、日记及未来任意结构化流——能力更全，菜单更瘦。

---

## 9. 增补（2026-12-10）：文档对齐审计 + 优化 backlog

> 背景：部署机 m64 已稳定运行一个多月无故障，但本地代码与部署版存在状态漂移，且 README/plan 与代码现实脱节。本节只做规划（**本轮未改代码**，仅对齐两份文档：README 已按 `b9fde9b` 代码现实修订；本节为审计结论与后续 backlog）。

### 9.1 基线事实（两机对齐审计）

- **代码同源**：m64 在 `b9fde9b`（2026-10-27 10:09 起 systemd 常驻，已运行 44 天+）；本地/GitHub 在 `73cb033`（仅多本文档）。全部 `.go`/`.md`/`.html`/`go.mod` 哈希一致，唯一源码差异：m64 独有未跟踪的 `engine/zz_cov_debug_test.go`（调试测试，直指生产数据路径，应删）；唯一文件差异：`config.yaml`（部署配置 vs 模板）。本地的 `watcher/` 空目录与 `rag-mcp-server` 旧二进制（10-09）为残留，仓内未跟踪。
- **部署版构建**：`go1.27.1`、CGO_ENABLED=1、GOAMD64=v1、vcs.modified=true（因上述调试测试未跟踪）；`/api/info` 报 `version:"dev"`——ldflags 未 stamp 版本（repo  README 的构建命令也未带 `-X main.version`）。
- **规模实测**：8 个 collection（registry 口径 ~19.8k chunks，其中 `osho-book` 18,309 占九成）；`Vectra/` 1.7GB / 478 个 `index.json`，`docs/` 126MB / 444 篇 vault 文档；进程 RSS ~599MB、**峰值 2.0GB、swap 495MB**（Dell-M6400，老硬件）。
- **部署配置漂移（本地模板 ≠ m64 现实）**：m64 `config.yaml` 为 `vector_dim: 768`、`embed_timeout_seconds: 65`、`rerank_timeout_seconds: 95`、`backup_url: ""`、`oneapi.base_url: http://127.0.0.1:3000`（本地模板为 1024/180/180 异地 endpoint）；运行时 `settings.json`（WebUI 权威）为 `default_threshold: 0`、`query/doc_max_chars: 500/500`、`embed_batch_size: 2`、`default_search_provider: tavily`。**admin 登录门部署上是关的**（username/password 被注释，`/api/info` 确认 `auth_enabled:false`）；one-api 本地 :3000 与 SearXNG 回环 :8899 均在监听。
- **日志实证**：审计日志自 2026-09-25 未轮转（<20MB 跳过启动轮转）跨重启保留至今；错误以 embedding 5xx（重试 3 次后失败）为主、rerank deadline/500 次之——错误源在上游 one-api 通道，不是本服务逻辑。`read_document` ~20% 错误率集中在 document not found（路径解析类），单列观察（登记于 §9.3 附带项，不单独立案）。
- **m64 机器面残留（非仓库文件，本轮不动）**：9 个 `rag-mcp-server.bak-*` 二进制 + 多个 config/settings `.bak` 堆在部署目录；`/etc/systemd/system/rag-mcp-server.service` 描述仍写 "Qdrant + Vectra"，且 `StandardOutput=append:/tmp/rag-mcp.log` 与程序自写 `logs/rag-mcp.log` 双份落盘；仓内无 LICENSE 文件（README 的 MIT 声明无文件背书）。

### 9.2 文档对齐记录（本轮已完成，代码未动）

README 中以下几节停留在 9 月下旬（Qdrant 在 `f9f61b3` 2026-10-07 改为 vectra-only 后从未回补；web/vault 章为 10 月下旬的新鲜内容，已复核保留）：

- 删除/改写：双后端选型表、"vectorize 时选数据库"、**Qdrant→vectra failover 整章** → 改为 vectra-only + 遗留值归一化说明；`qdrant:` 配置块删除；运行时设置中 `active_backend`/`failover_enabled`/`default_collection_qdrant` 标记为遗留兼容键，并补登 `bm25_enabled`/`fusion_method`/`embed_batch_size`/`embed_providers`。
- 工具表补登缺失的 `get_chunk`/`update_memory`/`tag_tree`（README 原表 13/16），修正 `search_memory`/`store_memory` 的 failover 表述与 `set_collection_meta` 的 backend 表述。
- 删除已移除的 per-page `max chars` 描述（`5494bb6` 已删 cap）；维护命令补 `docs-prune`/`docs-repair`；Chunking 章按策略化现状重写（window 默认、overlap 仅 window 生效）；部署章补 GOAMD64 与 systemd/`EnvironmentFile` 现实；`/mcp` 无鉴权加安全提示（与 §9.3 P0-2 联动，文案先行、实现待拍板）。
- plan.md 本身：§0.2 补全前端口径证据、§2 修正 `get_chunk` 处置、头部基线更新。
- **未做（登记后续）**：`rag-mcp-skill.md` 未审（与 README 三处重复维护，建议单独立项对齐或收敛为一份）；LICENSE 文件缺失；m64 上 systemd unit 描述与双份 stdout 属机器面配置，不在本仓。

### 9.3 优化 backlog（按优先级，本轮只登记不实施）

**P0 — 止血（稳定性/安全）**

1. **构建与验证链**：本机工具链默认 GOAMD64 较高导致 `go test/vet` 在部分机器直接拒绝运行；仓内无 CI/Makefile/lint。→ Makefile（build/test/vet/fmt）+ CI（双 GOAMD64 冒烟），README 构建命令固化 `GOAMD64=v1`（已写入 README）。部署二进制 stamp 版本（`version=dev` 现状不可观测）。
2. **jobs panic 防护**：`Submit/runIndex` goroutine 无 recover（历史 `a415ab0` 修过，又在 `a35dc5c` revert 中被连带撤掉），一次坏输入杀全进程。→ 重新引入 recover + panic 用例；`finish()` 在 `m.mu` 内做文件 IO（readFileSHA/AppendHistory），移出锁。
3. **settings.json 原子写 + 损坏响亮失败**：现为直接 `WriteFile 0644`（registry/auth 均 tmp+rename），断电截断后 `load()` 静默吞解析错误回落默认值。→ 共享 atomic-write（tmp+rename+fsync）；解析失败 loud error 或保留备份。
4. **collection 名校验下沉 Engine**：现有 regex（`webui/files.go:26`）只护 create/submitIndex 两个入口；MCP 面与 delete/meta 路径无校验，`collectionDir` 直接 Join、`DeleteCollection` 是 `os.RemoveAll`。→ 校验收敛到 Engine 一处。
5. **/mcp 鉴权与 HTTP 兜底**：`/mcp` 全工具（含破坏性）无鉴权裸奔于 `0.0.0.0:8199`，admin 开关只护 :8198；且 `io.ReadAll` 无上限、无 Server 超时、无 graceful shutdown（systemd 重启硬杀时 catalog/index 双写非事务仅靠单文件原子兜底）。→ 与 §4 toolset 分层同改：agent 档只读子集 + `/mcp` token（**待拍板：one-api 聚合转发是否支持透传 header**，README 注册示例现为 `auth_type:"none"`）；`MaxBytesReader` + Server 超时 + signal 优雅停机。

**P1 — 搜索正确性与性能天花板**

6. **Point ID 仍是 32 位 FNV**：`hasher.go` 注释称用 64 位 `ContentIDU64`，实际写入仍 `colHash|StringHash(chunk)`，32 位生日碰撞 ~7.7 万 chunks 量级、相同文本跨 source 互相覆盖。→ 切 `ContentIDU64`（读侧已兼容双格式，迁移=重建索引，`verify-deep` 现成）。
7. **`SearchMulti` 无 rerank 时不按 score 排序**直接截断 `top_k`；被跳过的 collection 只打 `log.Printf`，agent 看不到部分失败。→ merge 后降序排序；结果附 skipped 清单。
8. **全表扫描 + 每查重建 BM25 + 无界 cache**：向量搜索遍历全量 chunk 逐个 clone payload；`KeywordSearch` 每查全量分词重建索引；`indexCache` 永不淘汰且 `PrewarmAll` 启动全量载入——与 §9.1 峰值 2.0GB+swap 的实测互证。`osho-book` 单 collection 已 18k chunks/1.7GB 量级，线性外推无保护。→ 短期：BM25 索引随 cache 版本化、payload clone 延后到 top-N、cache 加字节上限；中期评估向量二进制列式格式替代 pretty JSON（当前 Float 文本膨胀数倍）或明确规模护栏。二选一需拍板（见 §9.4）。
9. **`dynLimiter.acquire()` 无 ctx 可永久阻塞**，170s search budget 切不断它；`EmbeddingClient.SetTimeout` 并发改 `httpClient.Timeout` 有 race。→ context-aware semaphore；timeout 字段初始化后只读/atomic。
10. **ctx 不走全链路**：`ToolHandler` 无 ctx，embed/rerank/docscan/web 全用 `Background()` 自建超时——客户端断开后仍干满 45–170s 还占 queryLimiter 唯一槽。注意「不取消在飞的单次 one-api 请求」是已论证的设计（`embedding.go:25-34`），要补的是 stage 边界取消（不重试、不进下一步）→ `ToolHandler(ctx, args)` 透传；docscan 与各 provider 已有 ctx，改造成本低。

**P2 — 结构清理**

11. **vectra-only 兼容壳清除**：全仓 76 处 qdrant/failover 字样，`stores` map 仅一成员、`storeFor` 忽略参数恒回 vectra、`usesCPUCompute()` 恒 true（GPU 常量死分支）、`CollectionExistsOnOther` 恒 false、`ensureCollectionPrefix` 死代码、`settings` 三个遗留键——与已修订的 README 一致，代码侧待清（预计 −300~500 行）。**先决问题：Qdrant 是正式放弃（推荐）还是保留双后端规划——决定删还是补。**
12. **巨型文件拆分**：`engine.go` 2160 行（Search 与 SearchMulti 两套逻辑已漂移：dimension 门禁一处查 store 一处查 registry）、`filestore.go` 1595 行（1477 起的 filter matcher 应独立）。纯搬家零行为变化，也是动 P1-8 的前提。
13. **重复实现**：`StringHash` 两份、`truncateRunes` 三份 → 抽小工具包（注意 `engine→chunking` 现有依赖方向）。
14. **可观测性**：全仓 `log.Printf`+stdout 落盘、无 slog/无 metrics/pprof；audit 仅启动轮转、长运行不滚（与 §9.1 日志跨 2.5 个月未轮转互证）；§5 的工具调用计数自动降级机制未建。→ slog 结构化（先换输出端不动调用点）、admin 面 metrics/pprof、audit 按大小滚动（或部署文档明确 logrotate）。

**明确不做（现阶段）**：迁移官方 MCP go-sdk——手写协议仅 ~330 行且 one-api 聚合兼容已实证（44 天运行），收益（session/SSE/annotations）要等出现「某客户端连不上」的实证再谈；短期补 `ping` 方法、tools/list 排序（当前 map 迭代序随机致缓存抖动）、工具 annotations（readOnly/destructive hint）、`ServerVersion` 硬编码 `0.1.0` 与真实版脱节修正，成本更低。

### 9.4 建议排期与待拍板

- **Round 1 止血**（纯工程不动行为）：GOAMD64/CI/Makefile/版本 stamp → jobs recover → settings 原子写 → collection 校验下沉 → SearchMulti 排序 → 死代码清理（含两机面残留：m64 删 `zz_cov_debug_test.go` 与 `.bak` 二进制堆，另行执行）。
- **Round 2 安全与工具面**：§4/§6-P0 toolset 收敛 + `/mcp` token 同改（注意 §0.2 修正：`get_chunk` 保留）→ HTTP 超时/请求上限/优雅停机 → ctx 贯穿 stage 边界。
- **Round 3 性能**：BM25 缓存 + cache 上限 + 存储格式评估；拆 `engine.go`/`filestore.go`（P2-12 前置动作）。
- **Round 4 清债收尾**：vectra 兼容壳清除（取决于拍板）+ slog/metrics；`record_*` 按 §6 P1–P3 另立项，待 app 侧 schema 定型再动，不与上混提。

**待拍板（动工前定）**：① `/mcp` 能否加 token——one-api 聚合转发是否支持透传 Authorization header？不支持则备选绑回环/只读档注册。② Qdrant 正式放弃？→ 决定 Round 4 删除清单。③ 存储格式：维持 JSON + 规模护栏，还是立项二进制格式（影响 Vectra/SillyTavern 互通卖点，需慎重）。④ 下一轮先 Round 1 还是直攻 Round 2——建议 Round 1 先行（1–2 天）。
