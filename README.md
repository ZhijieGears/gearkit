# gearkit

每个 Gear 都要的部分，Gear 仓库里只放它自己的工作。Gear 的规则见 launchpad 的 `docs/platform/gears.md`。

| 文件夹 | 内容 | 谁用 |
| --- | --- | --- |
| `go/` | Go 模块 `github.com/ZhijieGears/gearkit/go`：单独运行的入口（`serve --socket PATH` 或 `--port N`、`--ui`、`--data DIR [--fetch]`、`version`）、`/healthz`、`/manifest`、`Gear-Timeout` 头（剩余的时间预算，毫秒，作为请求的截止时间）、生成的服务拒绝的请求统一回 problem（RFC 9457，带 `code` 与 `retryable`）、优雅退出、JSON 日志 | Go 的 Gear |
| `go/datapack` | 数据包 `.gpk` 的读写、按清单打开与缓存下载；项目提供的表从 CSV 构建 | 读数据包的 Go 的 Gear |
| `go/datapack/build` | 数据包构建程序的命令行：取回来源、从存档构建、从 CSV 构建 | 各 Gear 的 `data/build` |

别的语言与共用的契约片段，等第一个用到它们的 Gear 时再加。

## 数据包

规则见 launchpad 的 `docs/platform/gears.md` 3.3 节；这里是 gearkit 怎样做。

- **格式**（`datapack.Format` = 1，小端）：`GEARPACK`、格式号、JSON 元数据（名字、版本、许可、署名、来源、列、精确索引与它们的列、范围索引），然后是定宽的行（起止日期加每列一个字符串偏移）、索引、字符串区。读入只读一次文件、解析开头，二分查找，常驻内存约等于文件大小。日期是 1970-01-01 起的天数；止日不含当天；`OpenFrom`、`OpenTo` 表示不封口。同一个键的两段时间重叠，构建时报错。
- **两种索引**：`Find(索引, 键)` 都按起始日期给出行。
  - 精确索引（元数据的 `keys`：索引名 → 列）：条目按代码再按起始日期排好序，找值等于键的行。
  - 范围索引（元数据的 `ranges`：索引名 → `encoding`、`start` 列、`end` 列，两端都含）：找范围含着键的行，例如 IP 地址落在哪一段。构建时用全部行（不论哪段时间）的起点与终点的下一个把键空间切成小段，每行给它盖住的每个小段一个条目（小段起点、行的终点、行号）；查时找不大于键的最后一个小段，留下终点不小于键的行。这样不同时期的范围可以任意交错，查一次仍是一次二分。同一小段上两段时间重叠的行，构建时报错。
  - 键的编码：范围的起止两列在包里存编码后的字节（比存文字小，三个月的 DB-IP 国家表约小四成），`Value` 读出时还原成文字。`ip` 是一个族字节加 4 或 16 个地址字节，IPv4 与 IPv6 分开排（来源用 `::/3` 这类范围盖住 IPv6 空间，含 IPv4 映射地址），IPv4 映射的 IPv6 地址（RFC 4291 2.5.5.2 节）按它的 IPv4 地址查。
- **清单**：`data:` 列出 Gear 发布的包（`name`、`format`、测过的 `version`、`release` 地址、`size`、`sha256`、`license`、`attribution`：许可要求的署名，同样写进包的元数据与 Release 说明）；`provided:` 列出要由项目提供的表（`name`、`format`、CSV 的 `columns`、`keys`：每个索引用哪几列）。
- **运行**：读数据包的 Gear 给 `gearkit.Gear` 的 `Open` 而不是 `Handler`；`serve --data DIR` 用目录调它，目录里放 `<名字>.gpk`。`datapack.Load` 按清单打开目录里有的包，`Set.Get` 对没装上的返回 `datapack.ErrMissing`，回成 `gear.data_missing`。单独部署时 `--fetch` 先把目录里缺的已发布的包按清单下载进来；由看管拉起时不加，目录由 `setup` 照项目的锁装好。
- **缓存与测试**：`datapack.Fetch` 按 sha256 先找 `<用户缓存目录>/gears/data/<sha256>.gpk`，没有再从 `release` 下载并核对；`datapack.Install` 把清单里测过的版本装进一个目录，测试与基准都用它。
- **构建**（`datapack/build`，各 Gear 的 `data/build` 调 `build.Main`；每个表一份 `build.Recipe`：许可、署名、某天来源提供哪些文件、怎样从记下的文件建行）：
  - `fetch <表> <来源目录>` 下载来源当天提供的文件，在 `sources.json` 记文件名、网址、取回日期与 sha256。来源目录是存档：内容没变的文件不改记录；来源不再提供的文件（例如按月发布、旧月份已撤下）留着；有一个下载失败就什么都不改。
  - `build <表> <来源目录> <输出目录>` 只读来源目录、核对每个记下的文件的哈希，同样的来源得到同样的字节，版本是最晚的取回日期。项目提供的表也可以有取回官方来源的构建程序（项目自己取、自己构建），它的列与索引只来自清单的 `provided`。
  - `csv <表> <文件.csv> <输出目录>` 按清单的 `provided` 从项目的 CSV 构建，CSV 的表头是那些列加 `valid_from`、`valid_to`（`YYYY-MM-DD`，空的不封口）。
  - `release <表> <文件.gpk>` 核对清单的 `data:` 列的正是这个包（版本、大小、sha256、许可、署名），印出 Release 说明：署名、许可与每个来源。
  - `list <表> <文件.gpk> <Release 地址> <gear.yaml>` 把包的版本、Release 地址、大小与 sha256 写进 `gear.yaml` 里这个表的 `data:` 条目（块式写法，`  - name: <表>` 开头），文件的其余部分不动；许可与署名与包不一致时报错、不写。按月自动取数的 workflow 用它（ZhijieGears/.github 的 README）。
  - 构建的结果同时放进缓存。
- **按期发布的整份来源**（每月一份全表）：构建程序把各期并成有效期——相邻两期里一样的行连成一段；一行在下一期变了或没了，就在下一期的日期封口；新的或变了的行从它出现那一期的日期开始；最早一期的行从那一期的日期开始（之前的情形来源没有给出），最新一期的行不封口。这样包里留着全部历史，按日期回答，与别的包一样。
- **只到年或月的日期**：来源只给出年或年月时，表的构建程序取那一年或那个月的第一天，并在构建程序里写明是哪些日期。理由：格式只存日，查询的结果是确定的；在那一年（月）里的日期按变更以后的状态回答，与来源能确定的最早的一天一致；另存精度会让每个调用方都要处理“说不准”的结果，而来源本身给不出更多。

## 错误

错误的响应体都是 `application/problem+json`，带 `type`、`status`、`code` 与 `retryable`：

| code | 状态码 | 可重试 | 什么时候 |
| --- | --- | --- | --- |
| `gear.invalid_request` | 4xx | 否 | 请求体解不开或不符合契约；`Gear-Timeout` 不合法 |
| `gear.not_found`、`gear.method_not_allowed` | 404、405 | 否 | 不是契约里的操作 |
| `gear.timeout` | 504 | 是 | 调用方的时间预算用完了 |
| `gear.data_missing` | 503 | 否 | 操作要用的数据包没有装上（`datapack.ErrMissing`） |
| `gear.internal` | 500 | 否 | 其余意外；原因记进日志，不返回 |

## 版本

Go 模块的标签是 `go/vX.Y.Z`。Go 1.27.4；生成的服务来自 ogen v1.27.0。

## 许可证

Apache-2.0。
