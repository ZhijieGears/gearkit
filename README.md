# gearkit

每个 Gear 都要的部分，Gear 仓库里只放它自己的工作。Gear 的规则见 launchpad 的 `docs/platform/gears.md`。

| 文件夹 | 内容 | 谁用 |
| --- | --- | --- |
| `contract/` | 契约片段：几个 Gear 交换结果用的同一种格式，与语言无关（OpenAPI 3.0.3 的 `components`），每种语言从它生成类型；现在有 `docstruct.yaml`（文档结构） | 各 Gear 的契约引用它 |
| `go/` | Go 模块 `github.com/ZhijieGears/gearkit/go`：单独运行的入口（`serve --socket PATH` 或 `--port N`、`--ui`、`--data DIR`、`--models DIR`、`--need-data GEAR=DIR`、`--need-models GEAR=DIR`、`--fetch`、`--config FILE`、`version`）、配置与加载单位、`/healthz`（装上的数据文件与模型在不在、大小变没变，哪些包可能过期，数据库连不连得上，有没有卡住的 WebAssembly 调用）、`/manifest`、`Gear-Timeout` 头（剩余的时间预算，毫秒，作为请求的截止时间）、生成的服务拒绝的请求统一回 problem（RFC 9457，带 `code` 与 `retryable`）、优雅退出、JSON 日志 | Go 的 Gear |
| `go/datapack` | 数据包 `.gpk`、照数据包发布的原始文件（编成 WASM 的库）与模型的读写、按清单打开与缓存下载；项目提供的表从 CSV 构建 | 读数据包或模型的 Go 的 Gear |
| `go/database` | Gear 存的数据：打开自己的 schema、跑迁移、给运行的角色授权、接到 `serve`；只有引入它的 Gear 才链接 pgx 与 goose。`go/database/dbtest` 给测试与基准建各自的库 | 要存数据的 Go 的 Gear |
| `go/docstruct` | `docstruct.yaml` 的 Go 类型（`Document`、`Page`、`Element`、`Box`、`Span`），读 JSON 时按片段的规则校验；片段原文 `docstruct.Fragment` | 读或写文档结构的 Go 的 Gear |
| `go/charset` | 按 WHATWG Encoding Standard 的标签与解码算法把各种字符集流式解成 UTF-8（另加 UTF-7、UTF-32 与 DOS 代码页），BOM 嗅探，声明的标签错了时的规则；编码经 golang.org/x/text | 读带字符集的文字的 Go 的 Gear（mail、tablefile） |
| `go/wasmpool` | 编译一个 WebAssembly 模块（wazero），在有上限的一组实例上跑调用；进程里的池共用一个编译缓存，可以把编出的机器码存进目录，重启后直接读 | 带 WebAssembly 模块的 Go 的 Gear |
| `go/cmd/wasmcache` | 部署时把给出的模块编进缓存目录 | 部署 |
| `go/cmd/fragment` | 把片段复制到 Gear 的 `contract/` | 各 Gear 的 `gen/generate.go` |
| `go/datapack/build` | 数据包构建程序的命令行：取回来源、从存档构建、从 CSV 构建；从钉住的输入可复现地构建原始文件 | 各 Gear 的 `data/build` |

别的语言等第一个用到它的 Gear 时再加。

## 数据包

规则见 launchpad 的 `docs/platform/gears.md` 3.3 节；这里是 gearkit 怎样做。

- **格式**（`datapack.Format` = 1，小端）：`GEARPACK`、格式号、JSON 元数据（名字、版本、许可、署名、是不是快照、来源、列、精确索引与它们的列、范围索引），然后是定宽的行（起止日期加每列一个字符串偏移）、索引、字符串区。二分查找。日期是 1970-01-01 起的天数；止日不含当天；`OpenFrom`、`OpenTo` 表示不封口。同一个键的两段时间重叠，构建时报错。
- **两种索引**：`Find(索引, 键)` 都按起始日期给出行。
  - 精确索引（元数据的 `keys`：索引名 → 列）：条目按代码再按起始日期排好序，找值等于键的行。
  - 范围索引（元数据的 `ranges`：索引名 → `encoding`、`start` 列、`end` 列，两端都含）：找范围含着键的行，例如 IP 地址落在哪一段。构建时用全部行（不论哪段时间）的起点与终点的下一个把键空间切成小段，每行给它盖住的每个小段一个条目（小段起点、行的终点、行号）；查时找不大于键的最后一个小段，留下终点不小于键的行。这样不同时期的范围可以任意交错，查一次仍是一次二分。同一小段上两段时间重叠的行，构建时报错。
  - 键的编码：范围的起止两列在包里存编码后的字节（比存文字小：DB-IP 国家表 2026-12 一期存文字约 56 MB，存字节 44 MB），`Value` 读出时还原成文字。`ip` 是一个族字节加 4 或 16 个地址字节，IPv4 与 IPv6 分开排（来源用 `::/3` 这类范围盖住 IPv6 空间，含 IPv4 映射地址），IPv4 映射的 IPv6 地址（RFC 4291 2.5.5.2 节）按它的 IPv4 地址查。
- **按国家、按语言拆开的表**（launchpad `docs/platform/gears.md` 3.3 节）：一个单位一个包，`<表>-country-<CC>`、`<表>-lang-<语言>`、`<表>-common`（`datapack.CountryPackage`、`LangPackage`、`CommonPackage`），同一个标签 `data/<表>/<版本>`，版本是整张表的来源最晚的取回日期。构建程序的 `Recipe.Units` 列出单位，`Recipe.Unit(单位)` 给出那个包的许可、署名、读哪些记下的文件（包的来源只列这些）与怎样建行；来源目录整张表一个。
- **原始文件**（编成 WASM 的别的语言的库；launchpad `docs/platform/gears.md` 3.3 节）：照数据包发布，但不是 `.gpk`。
  - 清单的 `data:` 条目多一个 `file:`（装在数据目录里的文件名，例如 `zxing.wasm`），没有 `format`；其余字段（`name`、`version`：上游的版本、`release`、`size`、`sha256`、`license`、`attribution`）与包一样。`Install`、`Fetch`、`setup` 与健康检查都按 `file` 认它。
  - 运行时它是一个加载单位：`Set.File(名字)` 只读映射它、给出字节（`Set.Close` 之前有效），没装时 `ErrMissing`（回成 `gear.data_missing`）；`Set.Get` 只认包。Gear 从它建出的东西（例如编译好的 WASM 模块）用同名的 `gearkit.Unit` 登记，与派生的索引一样。
  - 构建：`build.Recipe` 只填 `File`：`Name`（发布的文件名）、`Version`（上游版本，标签 `data/<名字>/<版本>`）、`License`、`Attribution`、`Inputs`（每个输入的名字、网址、sha256；工具链这类按平台不同的写 `Platform`，`GOOS/GOARCH`）、`Build(输入的路径, 输出的路径)` 与 `SHA256`。`build <名字> <输出目录>` 按 sha256 下载这个平台的输入（进缓存），调 `Build`，结果的 sha256 必须等于 `SHA256`：不等就是不可复现，或者查清原因后改钉新的值（报错里有实际的值）。输入钉在构建程序里，没有来源目录，`fetch` 不适用。
  - `list <名字> <输出目录> <仓库地址> <gear.yaml>` 写它的条目（Release 地址 `<仓库地址>/releases/download/data/<名字>/<版本>/<文件>`）；`release <名字> <输出目录>` 核对清单列的正是这个文件，印出说明：署名、许可、sha256 与每个输入的网址和 sha256。
- **模型**（清单的 `models:`；launchpad `docs/platform/gears.md` 3.3 节）：条目与原始文件相同（`name`、`file`、`version`、`release`、`size`、`sha256`、`license`、`attribution`，没有 `format`），只是装在模型目录里，不在数据目录：launchpad 的 `setup` 装进 `.gears/models/<Gear>/`，单独运行时是 `serve --models DIR`。运行时与原始文件一样是一个加载单位：`Set.File(名字)` 只读映射、打开时比大小、没装时 `ErrMissing`（回成 `gear.data_missing`），也算进 `Set.Installed`、健康检查与 `--fetch`。模型目录经 `gearkit.Config.Models` 交给 Gear（不在配置的 JSON 里：`serve` 从 `--models` 填，launchpad 在进程内打开 Gear 时填 `.gears/models/<Gear>`，数据目录同样是 `.gears/data/<Gear>`：每个 Gear 只读自己的目录），`Units.Data(数据目录, 清单)` 照它一起打开模型；所以有模型的 Gear 用 `Units.Data`，直接调 `datapack.Load(目录, …)` 的只打开数据目录、模型都算没装（要两个目录时用 `datapack.LoadDirs`、`SnapshotDirs`、`InstallDirs`）。数据包、原始文件、项目提供的表与模型的名字在一个清单里不能重复：它们是同一组加载单位。
- **清单**：`data:` 列出 Gear 发布的包（`name`、`format`、测过的 `version`、`release` 地址、`size`、`sha256`、`license`、`attribution`：许可要求的署名，同样写进包的元数据与 Release 说明；来源按固定周期发布的表还有 `updates`，见下面的“可能过期”）；`provided:` 列出要由项目提供的表（`name`、`format`、CSV 的 `columns`、`keys`：每个索引用哪几列）；`needs:` 列出调用的 Gear（`gear`、`major`；launchpad `docs/platform/gears.md` 2.2 节）。
- **运行**：Gear 给 `gearkit.Gear` 的 `Handler`（没有配置也不读数据的）或 `Open` 之一。`serve [--data DIR] [--models DIR] [--config FILE]` 用数据目录与配置调 `Open`：清单列了数据（`data:` 或 `provided:`）的必须给 `--data`，没列的不能给、`Open` 拿到的目录是 `""`；列了 `models:` 的必须给 `--models`，没列的不能给；配置与有没有数据无关，只给 `Handler` 的 Gear 不能给 `--config`。每个包与原始文件是一个加载单位（launchpad `docs/platform/performance.md` 第 2 节）：`Units.Data(目录, 清单)` 在启动时打开装上的，配置里懒的留到第一次 `Set.Get`、`Set.File` 才打开；没装上的返回 `datapack.ErrMissing`，回成 `gear.data_missing`；打开时文件的大小要等于清单的 `size`（包与原始文件都是；项目提供的表清单里没有大小，不比），不等的那个单位打不开、返回错误：`setup` 安装时已按 sha256 核对，大小不同说明文件之后被换过或坏了，比大小不用重算哈希；`Set.Installed(前缀)` 列出装上的，例如一张拆开的表装了哪些国家。
- **调用的 Gear**（`needs`）：每个 Gear 只读自己的目录，所以被调的 Gear 的数据与模型在它自己的目录里（launchpad 是 `.gears/data/<被调的 Gear>`、`.gears/models/<被调的 Gear>`）。`gearkit.Gear.Needs` 按名字给出 `needs` 整条链上每个 Gear 的清单（Gear 的 `cmd` 从被调的 Gear 的包里取 `Manifest`），`serve` 对链上每个 Gear 照它的清单要求 `--need-data <Gear>=DIR`、`--need-models <Gear>=DIR`（规则与自己的 `--data`、`--models` 相同；不在链上的名字、链上缺清单、`Needs` 多给的都报错），`--fetch` 一起装，健康检查一起看（前面带 `<Gear>/`）。目录经 `Config.Needs` 交给 Gear（不在配置的 JSON 里）；被调的 Gear 自己的配置写在配置 JSON 的 `needs.<Gear>` 下，整条链的都写在最外层这一处。Gear 调 `Config.Need(名字)` 得到被调的 Gear 的数据目录与配置（带上它的模型目录与整条链的 `Needs`），交给那个 Gear 的 `New`；链上没给目录的返回错误。
- **健康检查**：给了 `--data` 或 `--models` 时，`serve` 在启动时记下两个目录里清单列的每个文件的大小；`/healthz` 再看一遍，有文件不见了或大小变了就回 503 与 `{"status":"failing","problems":[…]}`，否则 `{"status":"ok"}`。可能过期的包不算问题：照样回 200，在 `stale` 里列出（`{"status":"ok","stale":["holidays: version 2026.01.05, the source publishes every P1Y"]}`；503 时同样列）。不重算哈希，也不为此加载（安装时 `setup` 已按哈希核对过）。比的是启动时的大小；与清单的大小在打开单位时已经比过。卡住的 WebAssembly 调用也是问题，不论给没给目录（见“WebAssembly”的“时间预算”）。
- **配置与加载单位**：配置是一个 JSON 对象，形状照清单的 `config`，`serve --config FILE` 读进来交给 `Open`。各 Gear 共用的一项是 `lazy`：第一次用到时才加载的单位，`path.Match` 的模式（例如 `["entityforms-lang-*"]`），默认都在启动时加载；`needs` 是被调的 Gear 的配置（见上面的“调用的 Gear”）；其余是 Gear 自己的设置（`Config.Raw`）。一个 Gear 的全部单位都在一个 `gearkit.Units` 里：数据包与原始文件由 `Units.Data` 登记，Gear 从代码或数据建出来的东西（规则表、派生的索引）用 `gearkit.Unit` 登记（与包同名的就是那个包派生的索引，加载它时连包一起打开；同一个名字登记两次会 panic），`Units.Start` 在启动时加载不懒的。`Units.Names` 与 `Units.Load(名字)` 列出与单独加载每个单位，devkit 的 `bench.Load` 用它们量加载的读数，所以 Gear 的 `bench/load` 要拿到这个 `*Units`。`gearkit.LoadModes()` 给出两种方式的配置：测试在启动时加载的方式下跑全部用例，懒加载只验证每个单位第一次用到时加载得上、几个请求同时第一次用到时安全（launchpad `docs/platform/performance.md` 第 2 节，做法见 launchpad 的 Gear 模板）。单独部署时 `--fetch` 先把目录里缺的已发布的包、原始文件与模型按清单下载进来；由看管拉起时不加，目录由 `setup` 照项目的锁装好。
- **打开与写入**（只支持 Unix）：`datapack.Open` 用 mmap 只读映射文件，只解析开头。文件页在页缓存里，可以回收，映射同一文件的进程共用，不占 Go 的堆；`Pack.Close`、`Set.Close` 解除映射，之后不能再用。理由是 refcodes 的实测：100 万行的表，读进内存约 17 ms、69 MB 堆，映射约 25 µs、几乎不占堆，查询在波动之内相同（refcodes 的 `candidates.yaml`）。Gear 只跑在 Unix 上；要 Windows 时再写它的实现。映射着的文件被原地改写会让进程崩溃（SIGBUS），所以写数据包一律用 `datapack.WriteFile`：同一目录里的临时文件，fsync，改名替换。`Install`、缓存与构建的输出都这样写，已经打开的包照样读旧的那一份。
- **缓存与测试**：`datapack.Fetch` 按 sha256 先找 `<用户缓存目录>/gears/data/<sha256>`，没有再从 `release` 下载并核对；`datapack.Install` 把清单里测过的版本（包与原始文件）装进一个目录（目录里已有的同名文件 sha256 不同就替换），测试与基准都用它。
- **构建**（`datapack/build`，各 Gear 的 `data/build` 调 `build.Main`；每个表一份 `build.Recipe`：许可、署名、某天来源提供哪些文件、怎样从记下的文件建行）：
  - `fetch <表> <来源目录>` 下载来源当天提供的文件，在 `sources.json` 记文件名、网址、取回日期与 sha256。来源目录是构建要读的存档：内容没变的文件不改记录；构建程序不再提供的文件删掉（Git 的历史里还有）；有一个下载失败就什么都不改。
  - `build <表> <来源目录> <输出目录> [<版本>]` 只读来源目录、核对每个记下的文件的哈希，同样的来源与版本得到同样的字节。版本是最晚的取回日期（`2026.12.06`）；这个版本已经发布、同一天来源又变了时，给出 `<日期>.<n>`（n 从 2 起，例如 `2026.12.06.2`）作第四个参数，别的写法报错（launchpad `docs/platform/gears.md` 3.3 节）。不给版本时，清单里这张表的版本是来源日期的 `<日期>.<n>` 就用它：测试里从存档重建的包与发布的一样，不必自己传版本。项目提供的表也可以有取回官方来源的构建程序（项目自己取、自己构建），它的列与索引只来自清单的 `provided`。
  - `csv <表> <文件.csv> <输出目录> [<版本>]`（版本是当天的日期，同一天再建时同样加 `.<n>`）按清单的 `provided` 从项目的 CSV 构建，CSV 的表头是那些列加 `valid_from`、`valid_to`（`YYYY-MM-DD`，空的不封口）。
  - `build` 对拆开的表一次建出全部单位的包，每个包印一行（名字、版本、大小、sha256）。
  - `release <表> <文件.gpk | 目录>` 核对清单的 `data:` 列的正是这个包，或目录里这张表的每个包（版本、大小、sha256、许可、署名；清单列了而目录里没有、目录里有而清单没列都报错），印出 Release 说明：每种署名与许可一次（几个包时写明覆盖哪些包），每个来源一次。
  - `list <表> <目录> <仓库地址> <gear.yaml>` 把目录里这张表的包写成 `gear.yaml` 的 `data:` 条目（块式写法；Release 地址是 `<仓库地址>/releases/download/data/<表>/<版本>/<包>.gpk`），替换这张表原有的条目，文件的其余部分不动；`release` 与 `list` 也核对、写出 `updates`。
  - 构建的结果同时放进缓存。
- **快照**（只问“现在”的数据，例如 IP 归属地；launchpad `docs/platform/gears.md` 3.3 节）：构建程序的 `Recipe.Snapshot` 为真时，包只是来源最新的一期，元数据记 `snapshot: true`，每行都不封口（有一行带期间，构建时报错），查询不按日期。构建程序只提供最新的一期，所以存档里只有这一期。需要时手动取一期、发一版。
- **可能过期**（launchpad `docs/platform/gears.md` 3.3 节）：来源按固定周期发布的表，构建程序写 `Recipe.Updates`（按国家或语言拆开的表在各单位的 `Package.Updates` 里各写各的：每个来源的周期不同），ISO 8601 的时长（只用年、月、周、日：`P1Y`、`P3M`、`P1W`）；它写进包的元数据与清单的 `updates`。包的版本是取回来源的日期，过了这个周期来源多半已经发了新的一期，包就“可能过期”：`datapack.Stale(版本, 周期, 日期)`、`Pack.Stale(日期)`、`Published.Stale(日期)`。没有固定周期的来源不写，永远不算过期；原始文件与模型是上游的版本，不写；构建程序的 `Build` 不能自己设周期。Gear 的回答在 `version` 旁边带 `stale`（`Pack.Stale(time.Now())`），调用方知道答案可能落后；`/healthz` 列出可能过期的包。来源写明内容管到哪一天的（例如一年的节假日只公布到年底），`Build` 把这一天写进元数据的 `covers`（`2026-12-31`），Gear 回答这一天之后的日期时可以据此说明。
- **只到年或月的日期**：来源只给出年或年月时，表的构建程序取那一年或那个月的第一天，并在构建程序里写明是哪些日期。理由：格式只存日，查询的结果是确定的；在那一年（月）里的日期按变更以后的状态回答，与来源能确定的最早的一天一致；另存精度会让每个调用方都要处理“说不准”的结果，而来源本身给不出更多。

## 存的数据

规则见 launchpad 的 `gears/README.md` 2.2 节：Gear 只碰自己的 schema `gear_<名字>`（名字里的 `-` 换成 `_`），用自己的数据库角色。这里是 gearkit 怎样做。

- **清单**：`database: {postgres: 16, extensions: [vector]}`——能跑的最低主版本（至少 16），迁移里建的扩展。不存数据的不写。
- **迁移**：`migrations/00001_<做什么>.sql`，goose 的格式，只有 `-- +goose Up`；Gear 的根包导出 `//go:embed migrations/*.sql` 的 `var Migrations embed.FS`。表名不用写 schema：迁移与运行时的 `search_path` 都是 `gear_<名字>, public`。扩展写成 `CREATE EXTENSION IF NOT EXISTS vector SCHEMA public`，几个 Gear 共用一份；不受信任的扩展（vector 1.0.0 就是）只有超级用户能建，迁移的角色不是时，由管理员先在 `public` 里建好，这一句就不做事。
- **`database.Migrate(ctx, url, gear, role, files)`**：以表的所有者跑还没跑过的文件，再让运行的角色 `role` 读写这个 schema 里现有的与以后的表和序列，别的都没有（`role` 为空或就是所有者时不授权）。版本表是 `migrations.gear_<名字>`。与 launchpad 自己的迁移用同一把建议锁，同一个库上轮流跑。每个文件一条新连接，`SET` 的东西带不到下一个文件；等锁的上限默认 10 秒，`NO TRANSACTION` 的文件也一样，文件里可以用 `SET LOCAL` 另定。
- **`database.Open(ctx, url, gear)`**：pgx 的连接池，语句 30 秒、等锁 10 秒、事务空闲 60 秒为上限，连接超时 10 秒（URL 里写了就照写的），先 Ping。请求的 `ctx` 传给查询，时间预算用完时查询在服务端也停下。
- **在 launchpad 里**：它的 `migrate` 调 `database.Migrate`，打开 Gear 时把这个 Gear 的角色的 URL 放进 `Config.Database`；`needs` 链上的放进 `Config.Needs[名字].Database`，`Config.Need` 照样交给被调的 Gear。
- **单独运行**：`gearkit.Gear` 的 `Databases: map[string]gearkit.Database{"<名字>": database.For(<包>.Migrations)}`，`needs` 链上存数据的 Gear 也各写一项。`serve` 启动时先核对服务端的版本、跑迁移，再打开 Gear。URL 只从环境变量来（参数在进程列表里看得到，URL 带口令），也不记日志：

  | 环境变量 | 什么 |
  | --- | --- |
  | `GEAR_DATABASE_URL` | 这个 Gear 的角色；存数据的 Gear 必须给 |
  | `GEAR_DATABASE_URL_MIGRATE` | 表的所有者，与上面不是同一个角色时给 |
  | `GEAR_NEED_DATABASE_URL_<名字>`、`GEAR_NEED_DATABASE_URL_MIGRATE_<名字>` | `needs` 链上的 Gear 的；名字大写，`-` 换成 `_` |

- **错误**：查询的错误原样返回，`gearkit.ProblemFor` 分得清（见“错误”）。`/healthz` 每次连一次库，连不上时 503，`problems` 里是 `database: …`。
- **测试**：`dbtest.New(t, "<名字>", Migrations)` 给这个测试一个迁移好的库，测完删掉；`.URL` 交给 `Config.Database`，角色的权限与正式运行时一样，`.OwnerURL` 是同一个库的管理员。同样的迁移只跑一次，做成模板库，每个测试复制一份（本机约 40 毫秒）。基准这类不是测试的程序用 `dbtest.Create(ctx, "<名字>", Migrations)`，自己调返回的 `drop`；被杀掉没删的，一天以后做新模板时清掉。

  | 环境变量 | 什么 |
  | --- | --- |
  | `GEAR_TEST_DATABASE_URL` | 用这台服务器，URL 要是管理员的；不给时用 docker 起一个容器（镜像 `pgvector/pgvector`，版本钉住；本机的随机端口，内存上限 1 GB），留着给以后的运行与别的 Gear 用 |
  | `GEAR_TEST_POSTGRES` | 容器的主版本：16、17 或 18（默认） |

  容器的服务端关了落盘（`fsync` 等），量写入的性能时要用 `GEAR_TEST_DATABASE_URL` 给一台照正式配置的。

## 字符集

几个 Gear 读的文字带声明或要探测的字符集（邮件的 `charset`、CSV 文件），同一份字节在每个 Gear 里要读成同样的文字，所以解码只在 `go/charset` 一处。

- **按 WHATWG Encoding Standard**（[encoding.spec.whatwg.org](https://encoding.spec.whatwg.org/)，浏览器读网页的同一套规则）：标签到编码的对照、每种编码的解码算法与索引都照它；`go/charset/whatwg/` 是它的 `encodings.json` 与全部索引文件（2024-09-18 版，CC BY 4.0，© WHATWG），`go generate ./charset/...` 由它们生成 `tables.go`（编码、标签与索引都是常量，包初始化时不分配）。测试逐个指针核对每张索引（单字节的每个字节，GBK、gb18030、Big5、EUC-KR、Shift_JIS、EUC-JP、ISO-2022-JP 的每个双字节组合，gb18030 每段四字节范围的起点）。
- **为什么不直接用 golang.org/x/text 的解码器**：v0.45.0 与标准有几千处不同：gb18030 的 GB 18030-2022 竖排符号与部首、用户自定义区与 7457 号指针，Shift_JIS 的用户自定义区与 ASCII 尾字节的处理，Big5 的四个组合字符，ISO-8859 与 windows-125x 里索引给了码点的 0x80–0x9F 字节；它们都成了 U+FFFD。编码（写出）仍用 x/text：它对标准里有的字都编得出来，往返由测试守着。
- **流式**：`Encoding.NewDecoder()` 是 `transform.Transformer`，按块喂与整段喂的结果一样（测试一字节一字节地喂）；坏的序列照标准成为 U+FFFD，UTF-8 每个最大的坏子段一个。另有标准之外的 UTF-7（RFC 2152）、UTF-32 与 IBM 的 DOS 代码页（437、850、852、855、858、860、862、863、865）及 Windows 代码页名（cp932、cp936）。
- **规则**：`Lookup` 按标签找编码（`us-ascii` 照标准是 windows-1252）；`Sniff` 读 BOM（UTF-8、UTF-16、UTF-32 与 gb18030 的 `84 31 95 33`）；`Mislabeled` 判断声明成旧字符集的字节其实是 UTF-8（合法的 UTF-8，至少两个多字节序列的首字节；可以只看开头一段）；`Decode` 是整段文字的读法：US-ASCII 里有 8 位字节、标签不认识时按 `Fallback`（合法的 UTF-8 就当 UTF-8，否则 windows-1252），声明错成旧字符集的 UTF-8 按 UTF-8 读，并报出 `Invalid` 或 `Unknown`；`CodePage` 把 Windows 代码页号换成标签。

## WebAssembly

- **池**：`wasmpool.New(wasm, Config)` 编译一次，`Pool.With(ctx, keep, f)` 取一个空闲的实例（没有且不到 `Instances` 个时新建，满了就等到 `ctx` 结束）交给 `f`（`ctx` 结束时怎样见“时间预算”）。`f` 返回错误时实例关掉、下次新建（陷入或调用失败后它的内存什么样都可能），`keep(err)` 为真的除外（模块自己报出、已经恢复的错误）。`Config`：
  - `Alloc`、`Free`、`FreeSized`：`Instance.Put` 分配并写入、`Release` 释放用的导出，`free(指针)` 或带大小的 `free(指针, 大小)`；模块没有时留空。
  - `Exports`：`Instance.Func` 给的函数。这些与 `Alloc`、`Free` 在 `New` 时就核对，缺了直接报错。
  - `Init`：每个新实例在模块的 `_initialize` 之后跑一次，可以把调用之间要留的东西（例如复用的缓冲区）放进 `Instance.State`。
  - `Host`：除 WASI 以外模块要导入的宿主模块。`System`：给实例系统的时钟与 `crypto/rand`，不给时是 wazero 确定的默认值（固定在 2022 年的时间、可重复的随机数）。`Features`：`api.CoreFeaturesV2` 以外要开的特性，例如用了 WebAssembly 异常的模块要 `experimental.CoreFeaturesExceptionHandling`。
  - `Cache`：不给时用进程的缓存 `ProcessCache()`；测试给自己的 `OpenCache(dir, log)`。
- **时间预算**：WebAssembly 的调用从外面停不下来（wazero 的 `WithCloseOnContextDone` 能停，但它在每个循环里查一次 `ctx`，实测让调用慢 2–5 倍，不开）。所以 `ctx` 先结束（`Gear-Timeout` 用完）时，`With` 立刻返回 `ctx` 的错误，调用在后台接着跑完；跑完后那个实例被关掉（状态不明，不论 `keep` 怎么说都不再用），名额才放出来。跑着的期间名额一直占着，`Instances` 照样限住池用的核数。`ctx` 没有结束的可能时（`context.Background()`）调用就在调用方的 goroutine 里跑。
  - **`f` 的约定**：`With` 返回错误之后，`f` 可能还在跑，所以 `f` 不能写调用方在 `With` 返回之后还会读的东西；`Instance` 与它的 `State` 属于实例，跟它一起关掉。`f` 里的 panic 照样到调用方；已被放下的调用 panic 时只记一条错误日志。
  - **卡住的调用**：过了截止时间 `StuckAfter`（`Config` 的字段，默认 `DefaultStuckAfter` 一分钟）还没跑完的调用算卡住，多半是恶意输入引起的死循环：它一直占着一个实例与一个核，直到进程重启。每个卡住的调用记一条警告日志（带池名），在它跑完之前，`/healthz` 回 503，`problems` 里列出 `wasm pool <池名>: 1 call still running 1m0s past its deadline`。部署照 `/healthz` 的 503 重启进程，这就是重启的信号。一分钟远长于任何正常调用（量到最慢的是 resvg 渲染大页面，几秒），又短到被占的核一两分钟内就能收回；有正常调用会跑得更久的 Gear 把 `StuckAfter` 调大。
- **编译缓存**：进程里所有的池经同一个 `wazero.CompilationCache` 编译，同一个模块在一个进程里只编一次。设了 `GEAR_WASM_CACHE`（一个目录）时编出的机器码还存进这个目录，重启后直接读：formulon.wasm 从约 2.3 秒到约 80 毫秒，hayro、labelize 从约 1.4–1.5 秒到约 50 毫秒；第一次写入与不用缓存一样慢，占的空间是模块的 2.5–4 倍。
  - **不设就只在内存里**：目录里是进程要执行的机器码，放在哪、哪个账号能写、什么时候清，都是部署的事；开发与测试的运行不该悄悄在共用的位置留下、依赖这样的文件。
  - **目录必须只属于服务的账号**：启动时目录不在就以 0700 建出；在的话它与它的每个子目录都要属于进程的用户、组与别人不能写，否则 `New` 报错、不启动。上层目录也不要让别的账号能改。
  - **出问题时照样编对，并记一条警告日志**（`slog`，不让启动失败）：目录写不了时只在内存里缓存；条目坏了（截断、内容出错，wazero 对机器码有 CRC-32，防的是意外，不防篡改）时 wazero 不重编、直接报错，池就在目录里的一个临时子目录重编一次，把新条目换上去，再照常从缓存读；换不上就不经缓存编译。别的 wazero 版本留下的条目，wazero 按头部的版本认出、删掉重编，不算问题。
  - **怎样存**：wazero（v1.12.0）把条目放在 `<目录>/wazero-<版本>-<架构>-<系统>/<键>`，键是模块、机器码格式与 CPU 特性的 SHA-256；先写临时文件再改名，读到一半的不会被别人看到。几个进程可以共用一个目录。
  - **部署的责任**：升级（换了 Gear 的版本或 wazero 的版本）时清空这个目录，旧版本的条目不会再被读到、也不会自己消失。
  - **预热**（可选）：部署时在跑 Gear 的机器上、以服务的账号，在 Gear 的模块里跑 `GEAR_WASM_CACHE=<目录> go run github.com/ZhijieGears/gearkit/go/cmd/wasmcache <模块.wasm>…`（照 Gear 的 `go.mod` 解析，wazero 的版本与 Gear 一样；版本不同的条目在另一个子目录里，用不上），或在程序里调 `Cache.Prepare`；在启动时加载的 Gear 启动一次也就填好了。

## 契约片段

- **一处定义**：片段的原文在 `contract/`，字段与规则（含义、取值范围、怎样校验）都写在它里面，这里不重复。每种语言的包带一份原文的副本，测试守着副本与原文一字不差（Go：`go/docstruct/docstruct.yaml`，改了原文跑 `go generate ./docstruct/...`），各语言的类型都对照它：Go 的测试核对每个 schema 的属性、必填与 `json` 标签一致，上限与类型的名字与常量一致。
- **版本**：片段随 gearkit 的版本走。Gear 用的是它 `go.mod` 里 gearkit 的那一版：`cmd/fragment` 从这一版的包里取出片段，复制到 Gear 的 `contract/` 旁边，Gear 的契约用相对路径引用它，所以 Gear 的契约目录自成一体，别的语言、契约比较与控制台都读得到，不用联网。片段只做向后兼容的改动（加可选的属性、加元素类型，元素类型本来就是可扩展的枚举）；要不兼容时另起一个片段名，不改原名的意思。
- **Go 的类型从 gearkit 来**：每个 schema 带 `x-ogen-type`，ogen 不再生成这些类型，生成的代码直接用 `docstruct` 的类型（ogen 把契约直接引用的 schema 生成成 `type Document docstruct.Document`，用时转换 `docstruct.Document(x)`；里面的字段已是 `docstruct` 的类型）。这些类型实现 ogen 的 `json.Marshaler`、`json.Unmarshaler`（用 jx 读写，不走反射）；ogen 不校验外部类型，所以 `Decode` 读完就按片段的规则校验，错误带 JSON Pointer，生成的服务回 `gear.invalid_request`。片段的上限是格式本身的；一个操作要更严的（一次最多几个文档、文字总长），写在它自己的 schema 里（包住引用的数组的 `maxItems`）或在代码里查。
- **零值是“没给”**：`Level`、`Page`、`RowSpan`、`ColSpan` 为 0、`Box` 为 nil、`ID`、`Text` 为空即没有给出；JSON 里明写的 0 或空的 `id` 不合法（片段的最小值都是 1）。`encoding/json` 照 `json` 标签也能读写，但不校验；校验调 `Validate`。

一个 Gear 用文档结构：

1. `go get github.com/ZhijieGears/gearkit/go@<版本>`（不低于带 `docstruct` 的版本）。
2. `gen/generate.go` 在 ogen 那一行之前加 `//go:generate go run github.com/ZhijieGears/gearkit/go/cmd/fragment ../contract docstruct`。
3. 加 `gen/ogen.yml`，内容是 `parser: {allow_remote: true}`：ogen v1.27.0 把指向别的文件的 `$ref` 也算作外部引用，默认不解析；契约里只引用 `contract/` 里的文件。
4. `contract/openapi.yaml` 用 `$ref: 'docstruct.yaml#/components/schemas/Document'`（`Element`、`Span`、`Box`、`Page` 同样），删掉自己写的同名 schema。
5. `go generate ./gen/...`、`go mod tidy`，把 `contract/docstruct.yaml` 与 `gen/ogen.yml` 一起提交。

## 错误

错误的响应体都是 `application/problem+json`，带 `type`、`status`、`code` 与 `retryable`：

| code | 状态码 | 可重试 | 什么时候 |
| --- | --- | --- | --- |
| `gear.invalid_request` | 4xx | 否 | 请求体解不开或不符合契约；`Gear-Timeout` 不合法 |
| `gear.not_found`、`gear.method_not_allowed` | 404、405 | 否 | 不是契约里的操作 |
| `gear.timeout` | 504 | 是 | 调用方的时间预算用完了；数据库里的语句到了时间上限 |
| `gear.data_missing` | 503 | 否 | 操作要用的数据包没有装上（`datapack.ErrMissing`） |
| `gear.database_missing` | 503 | 否 | 存数据的 Gear 没有配置数据库（`gearkit.ErrDatabaseMissing`） |
| `gear.database_unavailable` | 503 | 是 | 连不上数据库、连接断了、服务端在停或在起、连接满了、死锁、等锁超时（`gearkit.ErrDatabaseUnavailable` 或服务端的 SQLSTATE）；原因记进日志，不返回 |
| `gear.internal` | 500 | 否 | 其余意外；原因记进日志，不返回 |

## 版本

Go 模块的标签是 `go/vX.Y.Z`。Go 1.27.5；生成的服务来自 ogen v1.27.0；WebAssembly 跑在 wazero v1.12.0 上。

## 许可证

Apache-2.0。
