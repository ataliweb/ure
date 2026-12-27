# SQLite Integration

Copying a live SQLite `.db` file using `cp` or registering it as a generic `file` resource risks capturing torn pages if a write transaction or WAL checkpoint is active. Always register SQLite databases with `--kind sqlite`.

## Registering a SQLite Database

```bash
ure resource add \
  --id app-sqlite \
  --kind sqlite \
  --path ./data/app.db
```

Because URE uses pure-Go `modernc.org/sqlite` (zero-CGO), no system `sqlite3` CLI or `libsqlite3.so` shared library is required.

## Consistent Capture Semantics

When capturing a `--kind sqlite` resource:
1. URE opens a consistent online snapshot connection rather than blindly reading uncoordinated `-wal`/`-shm` segments.
2. Materializes a self-contained, consistent snapshot image with `VACUUM INTO`. The journal mode of your database is not changed.
3. Feeds that consistent image through the standard FastCDC + Zstandard + optional Envelope AEAD pipeline—meaning unchanged SQLite B-tree pages deduplicate heavily across consecutive checkpoints!

## Verification, Rehearsal & Health Probes

Validate restored SQLite consistency both offline (in an isolated sandbox) and post-recovery:

```bash
# Rehearse restoration in an isolated sandbox and verify PRAGMA integrity_check
ure recovery rehearsal <checkpoint_id> --health-sqlite ./data/app.db

# Execute recovery with mandatory post-swap SQLite integrity verification
ure recovery execute <checkpoint_id> --approve --health-sqlite ./data/app.db
```

If `PRAGMA integrity_check` returns anything other than `ok`, recovery rolls back automatically to the pinned `pre_recovery_checkpoint_id` and exits with code **`6`** (`ERR_HEALTH_CHECK_FAILED`).

## Best Practices for SQLite Workloads

1. **Close Active Writers Before Restore**: On Windows especially (and on Linux when apps cache prepared statements or WAL file descriptors across unlink/rename), stop or quiesce the application before running `ure recovery execute`.
2. **Sidecar Files**: URE moves `-wal`, `-shm` and `-journal` files of the replaced database out of the way together with it, and puts them back on rollback. An application that still has the old file open keeps writing to it, so stop it first.
3. **Combine With Config Checkpoints**: Register both `./config` and `./data/app.db` in the same URE workspace so a single checkpoint captures coherent config + schema state together.
4. **Locked Databases**: If another process holds the database exclusively, the checkpoint fails with `ERR_IO`. There is no fallback to copying the raw file.
5. **Honest Limits**: For multi-gigabyte, high-TPS SQLite deployments requiring continuous sub-second PITR streaming, pair URE release/migration checkpoints with dedicated WAL streaming tools (see [Non-Goals](../01-overview/non-goals.md)).

## Related Example

- [Database Migration Example](../12-examples/database-migration.md)
