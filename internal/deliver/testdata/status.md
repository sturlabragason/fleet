## Status: billing export

**Done:** the export job now retries on timeouts. Review is in [PR 42](https://dev.example.com/repo/pull/42?tab=files&view=1).
The nightly run is _green_ again.

Next steps:
- run the backfill for `2026-11`
- ask the data team to check totals

1. merge after review
2. deploy on Monday

```bash
make export SINCE=2026-11-01 && echo "<done>"
```

| Job | State | Runtime |
|---|---|---|
| export | ok | 4m |
| backfill | pending | - |
