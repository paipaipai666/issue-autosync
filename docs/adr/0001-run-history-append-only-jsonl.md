# Run history is append-only JSONL, not a database

The Panel needs per-Run and per-Step history: durations, exit codes, token usage, and enough
context to open a log. The worker today keeps no structured history and the host has no database.
We record history as one event per line in `log_dir/runs/YYYY-MM-DD.jsonl` and fold it at read
time. A database would buy queries we do not need, at the cost of a new runtime dependency, schema
migrations, and a second thing that can be corrupt while the worker is mid-task. JSONL stays
grep-able and `jq`-able for an operator, and a torn line loses one event instead of the history.
The trade-off: no indexes, so the Panel scans the retention window (30 days by default) and folds
in memory. When that stops being fast enough, the fix is a rollup file, not a database.