# Search index

[← Manual home](README.md)

*`/admin/search-index`*

How the text of every indexed document is split into searchable terms, and the button that re-splits documents indexed earlier. A release that changes the tokenizer (the first one that made Chinese, Japanese, Korean and Thai searchable is tokenizer version 2) only affects documents indexed or re-crawled afterwards; every older document keeps its old terms until it is rebuilt here. No re-crawl is needed, because the rebuild works from the text already stored.

![Search index with the out-of-date notice](images/search-index.png)

## Index status

A read-only summary: the tokenizer version this release uses, how many documents the corpus holds, and how many were indexed with an older tokenizer. When that last number is above zero, a banner at the top of the panel says so and names what is affected: searches in languages written without spaces (Chinese, Japanese, Korean, Thai) will not find those documents until the index is rebuilt. The same banner, linking here, shows on the [Overview](overview.md) page. A fresh install, or an index that was rebuilt completely, shows 0 and no banner.

Every document records the tokenizer version it was indexed with. That per-document record, not the run history below, decides what "outdated" means: a document saved by a crawl, an upload or a re-crawl is always current, and a document the rebuild failed on stays outdated and is picked up again by the next rebuild.

## Rebuild search index

"Rebuild search index" starts a background job that, for every document still on an older tokenizer version, re-splits its stored title and text, rewrites its search terms and length in one short transaction, and refreshes its local hash embedding (the dependency-free provider is built on the same tokenizer, so its old vectors are stale too). It never fetches anything from the web and never changes a document's text. Documents are processed in ID order in batches of 50.

While it runs, the page polls every two seconds and shows a progress bar and "N / total document(s) (X%)", where N counts documents rebuilt, failed and skipped (already current, or deleted in the meantime). Further rows show how many were rebuilt, how many failed so far, how many were skipped, how many hash vectors were refreshed, and when the run started. Everything is saved after every batch, so progress is shared with every admin session and survives a reload of the page.

![A rebuild in progress](images/search-index-running.png)

- **Cancel** asks the job to stop. It takes effect at the next batch boundary, at most 50 documents later, and the status first reads "Canceling…". Documents already rebuilt stay rebuilt; a later rebuild continues with the rest.
- **Restarts.** If the admin service restarts in the middle of a run, it continues automatically from its last checkpoint on startup. If the process that was running it died and nothing resumed it for five minutes, the page shows "Interrupted" with the progress it reached: Rebuild search index takes the run over, and Cancel finishes it.
- **Only one at a time.** While a run has a live heartbeat the button is disabled and the server answers 409 to a second start.
- **Nothing to do.** With no outdated documents the button is disabled.

After a run the page shows when it last ran and its result: documents rebuilt, failed, skipped, hash vectors refreshed, duration, the tokenizer version the index was verified at, and the last error if one stopped the run. "Finished with errors" means some documents failed; they remain outdated, and rebuilding again retries them.

![A finished rebuild](images/search-index-done.png)

## What the tokenizer does

The same rules split text when documents are indexed and when a query is parsed, so the two always agree.

- **Normalization.** Text is NFKC-normalized (fullwidth letters, ligatures and compatibility forms fold to their plain forms) and lowercased. Accents are **not** folded: `uber` does not find `über`, `cafe` does not find `café`, and `ä`, `ö`, `ü`, `ß` stay distinct letters.
- **Words.** Text is split on everything that is not a letter, a number or a combining mark. Marks stay inside their word.
- **Space-separated scripts** (Latin, Cyrillic, Greek, Arabic, Hebrew, Devanagari and others): whole words, at least 2 characters (not bytes, so a two-letter word like `go` is indexed). A word longer than 128 characters is dropped. German and English stopwords are still ignored.
- **Chinese, Japanese, Korean** (Han, Hiragana, Katakana, Hangul): overlapping two-character groups. `普通话` is indexed as `普通` and `通话`. A run of exactly one character is indexed as that single character.
- **Thai, Lao, Khmer, Myanmar**: overlapping three-character groups; a run shorter than three characters is kept whole.
- **Mixed text** splits where the script changes: `abc普通话` becomes `abc`, `普通`, `通话`.

See [Search & Chat](search-chat.md) for what this means when typing a query.

> **Worth knowing:**
> - Search keeps working during a rebuild, but results mix old and new tokenization until it finishes: an outdated document is still found by its old terms, and not yet by new-style ones.
> - A Chinese/Japanese/Korean query of exactly one character only matches documents where that character stands alone as a run (for example `苹果、梨、香蕉`), not the character inside a longer word, because longer runs are indexed as two-character groups.
> - Blocking or boosting a Chinese, Japanese or Korean term on [Settings](settings-content-rules.md) expands to its two-character groups; a blocked term blocks a page containing any one of them.
> - The rebuild deletes and re-inserts every affected document's search terms. On a large corpus on Postgres, run it off-peak, expect extra write-ahead-log volume, and run `VACUUM (ANALYZE) postings` afterwards. The vocabulary list refreshes within about ten minutes, and the average document length used for ranking within seconds.
> - If the hash embedding provider is switched off during a rebuild, its vectors stay stale until you run Recompute embeddings on [Embeddings](embeddings.md) after turning it back on. Embeddings from HTTP endpoints do not depend on the tokenizer and are untouched.
> - MySQL: the `postings.term` column must use a case-sensitive, accent-sensitive collation (a fresh install creates it as `utf8mb4_bin`). On an existing MySQL database run `ALTER TABLE postings MODIFY term VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL` before the rebuild; with a Latin-1 default CJK text cannot be stored at all.
> - Upgrade every instance (search, admin, crawl) before you click Rebuild. A new document saved by an older binary is recorded as version 1 and shows as outdated, so click Rebuild again afterwards; but an older binary that re-crawls a document that was already rebuilt does not touch its recorded version, so that document keeps old-style terms while showing as current.

---
← [Jobs](jobs.md) &nbsp;·&nbsp; [↑ Manual home](README.md) &nbsp;·&nbsp; [Search debug](search-debug.md) →
