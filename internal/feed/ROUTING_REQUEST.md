# MySQL routing addition requested

Feed currently has safe direct-pull read repair for all followed authors, but to truly optimize hybrid push/pull, please add these two EXTRA methods to *mysql.Store (not domain.Repository), plus author_delivery table in migration:

```
PullAuthorIDs(ctx context.Context, followed []int64, threshold int64) ([]int64,error)
MarkPullAuthor(ctx context.Context, authorID int64) error
```

`author_delivery(author_id BIGINT PRIMARY KEY, pull_mode BOOLEAN NOT NULL DEFAULT TRUE)` sticky routing row. MarkPullAuthor upserts pull_mode=TRUE. PullAuthorIDs returns any followed author with a sticky row OR COUNT(active followers)>=threshold, using one bound SQL query. Empty IDs returns []. Keep sticky mode after threshold demotion so historical un-fanned posts remain readable; eventual promotion task marks before skipping fanout. Future promotion/demotion migrations are out of current scope.

Feed will type assert optional RoutingRepository; if absent safe read repair pulls all. In fanout, persist MarkPullAuthor BEFORE skipping a large author, retry on error. Following direct query only selected pull IDs; inbox provides normal author writes. New follow backfill is async and authoritative; current normal-author unpublished tasks appear when worker processes. SQL fallback remains correct to eventual delivery contract.

Please message parent if you can implement, or parent can integrate after your implementation.
