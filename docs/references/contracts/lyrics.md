# 歌词契约

覆盖歌词 IPC：Streaming Source 歌词、AMLL client、LRCLIB client、Musixmatch client、LrcApi client、LRC/TTML/LYS parser、抓取优先链、SQLite cache，以及 `fetch_lyrics / fetch_lyrics_online / set_lyrics_offset / import_lyrics_files` 命令。

## 接口

1. `fetch_lyrics(song_id: String) -> LyricsPayload`
2. `set_lyrics_offset(song_id: String, ms: i64) -> ()`
3. `set_lyrics_font_step(step: i8) -> AppSettings`
4. `save_manual_lyrics(song_id: String, text: String) -> LyricsPayload`
5. 选择规则：逐字 > 逐行 > 纯文本；级别相同时依次为手动歌词、embedded、sidecar、在线来源（按用户设置的顺序，默认 `Streaming Source -> AMLL -> LRCLIB -> Musixmatch -> LrcApi`）。见 [ADR 0065](../../adr/0065-choose-lyrics-by-timing-level-and-keep-every-result.md)
6. 同名 sidecar 级别相同时依次取 `.ttml`、`.lys`、`.lrc`；每个文件必须能解析出至少一行歌词，否则忽略。sidecar 和手动导入的歌词文件依次按 BOM、UTF-8、GBK 解码；内嵌歌词会修复以 ISO-8859-1 存储的 GBK 和 UTF-8
7. SQLite `lyrics` 表保存当前使用的歌词和 `offset_ms`；`lyrics_candidates` 表保存每个来源的结果
8. 对同一首歌重复调用 `fetch_lyrics` 时，优先命中 SQLite cache，不重复发起 HTTP 请求
9. 歌词字号是全局显示偏好，不写入 `lyrics` 表；它走 `AppSettings.lyrics_font_step`
10. 本机逐字对齐：只由用户在歌词来源面板逐首启动，一次一首，可取消。输入是当前的逐行歌词和分离人声（没有分离时用原曲），结果以 `aligned` 来源存入 `lyrics_candidates` 并设为用户选择；处理期间歌词被改动时只保存、不切换。歌词与音频不符时不保存任何结果；没有对应模型或对不上的行保留逐行时间。模型按需下载到 `models/word-timing`，按大小和 SHA-256 校验，可在设置的“重置与删除”中删除。见 [ADR 0067](../../adr/0067-time-words-on-the-device-with-optional-models.md)
11. 歌词命令失败值统一为 `CommandError`，详见 [errors.md](./errors.md)

## Inputs / outputs / required dependencies

### Command: `fetch_lyrics`

**Input**

```json
{
  "song_id": "sha256 hash string"
}
```

**Output**

```json
{
  "song_id": "sha256 hash string",
  "lines": [
    {
      "time_ms": 35660,
      "text": "Look at the stars",
      "words": [
        {
          "time_ms": 35660,
          "end_ms": 36020,
          "text": "Look",
          "roman": null
        }
      ],
      "bg_words": null,
      "section": null,
      "roman": null
    }
  ],
  "source": "lrc_lib",
  "offset_ms": 0,
  "raw_lrc": "[00:35.66]<00:35.66>Look <00:36.02>at the stars"
}
```

**Miss output**

```json
{
  "song_id": "sha256 hash string",
  "lines": [],
  "source": null,
  "offset_ms": 0,
  "raw_lrc": ""
}
```

**Semantics**

1. `song_id` 对应 `songs.hash`
2. 后端会先检查 SQLite `lyrics` cache；命中后直接用 `parse_lyrics_auto` 解析缓存的原始歌词文本
3. cache miss 时，后端先读取本地歌词（内嵌标签和同名 sidecar）。有本地歌词就立即返回最佳的一份；它不是逐字歌词时，再在后台查找在线逐字歌词
4. 没有本地歌词时，同时请求所有已启用的在线来源：
   - 歌曲的 Streaming Source：source 已安装并声明 `lyrics` capability 时，调用 `lyrics.get {track_id}`（见 [protocol](./streaming-source-protocol.md#lyrics)），来源记为 `streaming:<source_id>`
   - AMLL `GET /v1/lyrics/search` then `GET /v1/lyrics/get`；仅在自信匹配且 TTML 含 word tokens 时命中
   - LRCLIB `GET /api/get`；依次使用 `lyricsfile` 的逐字数据、`syncedLyrics`、`plainLyrics`
   - Musixmatch 官方 API：`matcher.track.get`，再按曲目标记取 `track.richsync.get`、`track.subtitle.get`、`track.lyrics.get`。没有 API key 时不发请求；套餐不含某一级别（403）时降到下一级；截断的免费版歌词视为缺失
   - LrcApi `GET /jsonapi`；`lrc` 和 `lrc_ttml` 中取级别更高的一份
5. 得到第一份可用结果后，短暂等待可能更好的来源；已得到逐字歌词、且排在它前面的来源都已返回时，提前结束等待。等待结束时若最佳结果不是逐字歌词，且仍有来源未返回，立即由后台升级继续查找。Lyricsfile 和 richsync 在存储前转换为 TTML
6. 一旦抓到歌词，后端会先解析成 `Vec<LyricLine>`，再把原始歌词文本、来源和 `offset_ms = offset_ms_for_raw(raw)` 写入 SQLite（LRC `[offset:]`，可选 TTML 声明 offset，否则 0）。命令返回值从 cache 行重建，因此 payload 的 `offset_ms` 与磁盘一致。
7. 在线 provider 的请求失败不会被当作确定缺失；后端会继续尝试后续 provider，并且不会写入 negative cache。已安装并声明 `lyrics`、但被禁用或没有可运行 release 的 Streaming Source 按请求失败处理
8. 如果所有来源都 miss，命令仍然成功返回；只是 `lines = []`、`source = null`
9. 如果歌曲不存在、文件读取失败或歌词解析失败，命令返回 `CommandError`

### Command: `fetch_lyrics_online`

**Input**

```json
{
  "song_id": "sha256 hash string",
  "intent": "automatic_upgrade"
}
```

**Semantics**

1. 请求所有已启用的在线来源，不读取 embedded 或 sidecar
2. `intent` 必须为 `automatic_upgrade` 或 `user_replace`
3. `automatic_upgrade` 只能用级别更高的结果替换当前歌词。当前歌词是手动歌词、用户选定的来源（`pinned`）或逐字歌词时，不发请求
4. `user_replace` 使用最佳的在线结果，可以替换任何现有行。只有全部来源都确定缺失时，才写入 7 天 `absent` 负缓存
5. 每个来源的结果都写入 `lyrics_candidates`
6. 全部来源都给出确定答案时才盖 `word_timed_checked_at` 戳。429 / 5xx / timeout 不盖戳，该歌曲一小时内不再自动重试

### 切换来源

1. `SourceOptions(song_id)` 返回已保存的各来源及其级别，最佳的在前，并标出当前来源和是否为自动选择
2. `RefreshSourceOptions(song_id)` 重新请求所有来源后返回同样的列表，附带请求失败的来源；只有当前来源自己有了级别更高的歌词时，才更新当前歌词
3. `UseSource(song_id, source)` 使用该来源并设置 `pinned`；`source` 为空时恢复自动选择。每个来源各自保留 `offset_ms`

Probe-fresh upgrade is `NotApplicable`: persist unchanged, no publish. Command still returns the current cache row.

### Command: `import_lyrics_files`

**Input**

```json
{
  "paths": ["/path/to/song.lrc", "/path/to/another.txt"]
}
```

**Output**

```json
{
  "matched": [
    {
      "song_id": "sha256 hash string",
      "lrc_path": "/path/to/song.lrc",
      "song_title": "All for Nothing",
      "song_artist": "Linkin Park"
    }
  ],
  "unmatched": ["/path/to/not_found.txt"]
}
```

**Semantics**

1. 逐个读取 `paths` 中的文件，尝试用文件名（去扩展名）或 LRC 元数据中的 `[ti:]`/`[ar:]` 匹配本地库中的歌曲
2. 匹配成功且缓存写入成功 → 加入 `matched`；匹配失败或缓存写入失败 → 加入 `unmatched`
3. 缓存写入失败（SQLite 错误）时，文件会被加入 `unmatched` 并在 stderr 记录错误（包含 song hash 和文件路径），不会静默丢弃
4. 该命令不发起网络请求，只写本地 SQLite cache
5. `source` 固定为 `manual`（或 `manual_ttml` / `manual_lys`，取决于文件内容格式）

### Command: `set_lyrics_offset`

**Input**

```json
{
  "song_id": "sha256 hash string",
  "ms": 500
}
```

**Semantics**

1. `ms` 为该歌曲的用户手动 timing offset，单位毫秒，可正可负
2. 只有在该歌曲已经存在缓存歌词时，命令才会成功
3. 如果歌曲存在但还没有缓存歌词，命令返回 `CommandError`
4. 该命令只更新 SQLite 中的 `offset_ms`，不会重抓歌词

### Command: `save_manual_lyrics`

**Input**

```json
{
  "song_id": "sha256 hash string",
  "text": "[00:35.66]Look at the stars"
}
```

**Output:** `LyricsPayload` — the parsed lyrics with the detected source.

**Semantics**

1. The command parses the `text` as LRC, TTML, or plain text
2. The backend detects the source type from the content: `manual_ttml` for XML-starting text, `manual_lys` for LRC-starting text, `manual` for plain text
3. The command writes the raw text, detected source, and parsed offset to the SQLite `lyrics` cache
4. The command publishes the updated lyrics to the active remote library if one is connected
5. If the text cannot be parsed as timed lyrics, the backend falls back to plain-text lines
6. If the song does not exist, the command returns `CommandError`

### Command: `set_lyrics_font_step`

**Input**

```json
{
  "step": 1
}
```

**Output**

```json
{
  "stem_mode": "two_stem",
  "model_variant": "htdemucs",
  "language": "en",
  "hide_batch_separate": false,
  "hide_upgrade_all": false,
  "lyrics_font_step": 1,
  "library_sort_mode": "recently_imported"
}
```

**Semantics**

1. `step` 是全局歌词字号档位，允许值固定为 `-2..2`
2. 该命令将字号档位持久化到应用 `config.json`
3. 该命令不会修改 SQLite `lyrics` 表，也不会影响歌词抓取或 timing offset
4. 超出范围时命令返回 `CommandError`

### Shared type: `LyricsPayload`

| Field       | Type                   | Notes                                                           |
| ----------- | ---------------------- | --------------------------------------------------------------- |
| `song_id`   | `String`               | 对应 `songs.hash`                                               |
| `lines`     | `Vec<LyricLine>`       | 已按 `time_ms` 升序排序                                         |
| `source`    | `Option<LyricsSource>` | 无命中时为 `null`                                               |
| `offset_ms` | `i64`                  | 当前已持久化的 timing offset                                    |
| `raw_lrc`   | `String`               | 原始歌词文本；字段名保留历史命名，但内容可能是 LRC、TTML 或 LYS |

### Shared type: `LyricsSource`

| Serialized value        | Meaning                                                          |
| ----------------------- | ---------------------------------------------------------------- |
| `lrc_lib`               | LRCLIB lyrics: TTML converted from a Lyricsfile, LRC, or plain text |
| `musixmatch`            | Musixmatch lyrics: TTML converted from richsync, LRC, or plain text |
| `lrc_api`               | LrcApi timed LRC                                                 |
| `lrc_api_ttml`          | LrcApi TTML payload                                              |
| `amll`                  | AMLL native TTML that parsed as Word-timed Lyrics                |
| `streaming:<source_id>` | `lyrics.get` result of the song's Streaming Source (TTML or LRC) |
| `embedded`              | Audio tag embedded lyrics                                        |
| `sidecar`               | Same-name `.lrc` sidecar                                         |
| `sidecar_ttml`          | Same-name `.ttml` sidecar                                        |
| `sidecar_lys`           | Same-name `.lys` sidecar                                         |
| `manual`                | User-saved manual LRC/plain text                                 |
| `aligned`               | TTML whose words were timed on this computer from line-timed lyrics |
| `manual_ttml`           | User-saved manual TTML                                           |
| `manual_lys`            | User-saved manual LYS                                            |
| `absent`                | Negative cache (all sources miss, 7-day TTL)                     |

### Shared type: `LyricLine`

| Field      | Type                     | Notes                                                                     |
| ---------- | ------------------------ | ------------------------------------------------------------------------- |
| `time_ms`  | `u64`                    | 行起始时间，单位毫秒                                                      |
| `end_ms`   | `u64`                    | 行演唱结束时间，单位毫秒；来源未提供时为 `0`                              |
| `text`     | `String`                 | 当前时间戳对应显示的主歌词文本                                            |
| `words`    | `Option<Vec<WordToken>>` | 主唱逐词 timing；LRC/plain line 可为 `null`                               |
| `bg_words` | `Option<Vec<WordToken>>` | 背景人声逐词 timing；无背景人声时为 `null`                                |
| `section`  | `Option<String>`         | TTML section/song-part，例如 verse/chorus                                 |
| `roman`    | `Option<String>`         | Supplied Romanization; absent when `null`                                 |
| `agent`    | `Option<LyricAgent>`     | TTML singer identity; omit when absent. Old payloads can omit this field. |

### Shared type: `LyricAgent`

| Field   | Type                                   | Notes                                                                  |
| ------- | -------------------------------------- | ---------------------------------------------------------------------- |
| `id`    | `String`                               | Agent reference id. Multiple ids use one ASCII space as the separator. |
| `label` | `Option<String>`                       | First nonempty `ttm:name`, or `null`.                                  |
| `slot`  | `Singer1 \| Singer2 \| Group \| Other` | Case-sensitive serialized value.                                       |

The TTML parser reads `ttm:agent` declarations and `p` agent references.
Metadata namespace prefixes can differ from `ttm`. The parser resolves each
prefix. Only elements and attributes in `http://www.w3.org/ns/ttml#metadata`
declare or reference agents. Namespace URIs can use XML character references,
such as `&#x23;` or `&#35;` for `#`.
The parser unescapes XML references in agent
attributes, so `v1&#x20;v2` refers to two agents.
The first two `type="person"` declarations select `Singer1` and `Singer2`.
Later persons select `Other`. Line order and timestamps do not change these slots.
A `type="group"` declaration selects `Group`. Other types select `Other`.
An unnamed agent keeps a `null` label.
An undeclared reference keeps its id, a `null` label, and the `Other` slot.

A space-separated reference list selects `Group` when it has two or more
distinct ids. Repeated ids count once. The parser keeps reference order.
If each referenced agent has a label, the group label joins them with `/`.
The separator has one space on each side.
Otherwise, the group label is `null`. Empty references omit `agent`.
Word timings, `bg_words` (`x-bg`), `roman` (`x-roman`), and section metadata
do not depend on agent references. Agent-free documents keep their existing output.

### Shared type: `WordToken`

| Field     | Type             | Notes                                                          |
| --------- | ---------------- | -------------------------------------------------------------- |
| `time_ms` | `u64`            | 单词开始时间，单位毫秒                                         |
| `end_ms`  | `u64`            | 单词结束时间，单位毫秒                                         |
| `text`    | `String`         | 单词或 syllable 显示文本                                       |
| `roman`   | `Option<String>` | 与该词对齐的罗马音。无对齐发音时为 `null`。缺省字段视为 `null` |

### Shared error type: `CommandError`

歌词命令统一返回结构化错误，字段定义与错误码含义见 [errors.md](./errors.md)。

## Cache semantics

1. SQLite `lyrics` 表字段固定为：
   - `song_hash`
   - `lrc`（历史字段名；内容是原始歌词文本，可为 LRC/TTML/LYS）
   - `source`
   - `offset_ms`
   - `fetched_at`
   - `pinned`（用户选定了这个来源，自动查找不得替换）
   - `word_timed_checked_at`（nullable Unix seconds；Word-timed Upgrade probe，7 天 TTL，不出现在 `LyricsPayload`）
2. 当 embedded、sidecar 和全部在线 provider（歌曲的 Streaming Source、AMLL、LRCLIB、Musixmatch、LrcApi）都确定缺失时，后端会写入一条 `source = absent` 的负缓存行，避免在短期内重复发起网络请求
3. 负缓存行有 7 天 TTL（`NEGATIVE_CACHE_TTL_SECS`）。超过 TTL 后，`fetch_lyrics` / `fetch_lyrics_online` 会跳过缓存重新执行完整查找链，以便发现后续被添加到 AMLL/LRCLIB/LrcAPI 的歌词
4. 网络错误（非 definitive miss）不会写入负缓存
5. `source` 序列化值固定为：
   - `lrc_lib`（IPC；SQLite 仍为历史值 `lrclib`）
   - `lrc_api`
   - `lrc_api_ttml`
   - `amll`（IPC 与 SQLite 均为 `amll`）
   - `musixmatch`
   - `streaming:<source_id>`（IPC 与 SQLite 相同，例如 `streaming:netease`）
   - `embedded`
   - `sidecar`
   - `sidecar_ttml`
   - `sidecar_lys`
   - `manual`
   - `manual_ttml`
   - `manual_lys`
   - `absent`（内部负缓存，7 天 TTL；不出现在 `LyricsPayload.source`）

## Required dependencies

1. `reqwest` 负责 AMLL、LRCLIB 和 LrcApi HTTP 请求
2. `lofty` 负责读取内嵌歌词标签
3. `quick-xml` 负责 TTML 解析
4. `regex` 负责 LYS token 解析
5. `rusqlite` 负责缓存和 offset 持久化
6. `playback-position` 事件由播放契约（`playback.md`）提供，歌词契约本身不新增事件
7. 全局显示偏好由 settings 命令提供；歌词模块当前额外依赖 `AppSettings.lyrics_font_step`
8. `unicode-normalization` 负责 AMLL 标题/艺人匹配的 NFKC 规范化
