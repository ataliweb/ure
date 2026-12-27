package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/universal-recovery-engine/ure/internal/agent"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/mcp"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/saga"
	"github.com/universal-recovery-engine/ure/internal/server"
	"github.com/universal-recovery-engine/ure/internal/version"
)

type globalOpts struct {
	storage string
	jsonOut bool
	quiet   bool
	verbose bool
}

type stringSlice []string

func (s *stringSlice) String() string     { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error { *s = append(*s, v); return nil }

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(rawArgs []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Split on `--` first so child command flags (e.g., agent guard) are never consumed by URE.
	var ureArgs, passthrough []string
	dashIdx := -1
	for i, a := range rawArgs {
		if a == "--" {
			dashIdx = i
			break
		}
	}
	if dashIdx >= 0 {
		ureArgs = rawArgs[:dashIdx]
		passthrough = rawArgs[dashIdx+1:]
	} else {
		ureArgs = rawArgs
	}

	g, args, err := stripGlobalFlags(ureArgs)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}

	logLevel := slog.LevelWarn
	if g.verbose {
		logLevel = slog.LevelDebug
	} else if g.quiet {
		logLevel = slog.LevelError + 4
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: logLevel})))

	if len(args) == 0 {
		printUsage(stderr)
		return uerr.ExitInvalidInput
	}

	cmd := args[0]
	rest := args[1:]

	switch cmd {
	case "version", "--version":
		info := map[string]string{
			"version":          version.Version,
			"commit":           version.Commit,
			"build_date":       version.BuildDate,
			"protocol_version": "v1",
			"engine":           "go-static-zero-cgo",
		}
		if g.jsonOut {
			return emitJSON(stdout, info)
		}
		fmt.Fprintf(stdout, "ure %s (protocol v1, zero-CGO static engine)\n", version.Version)
		return uerr.ExitOK

	case "help", "--help", "-h":
		printUsage(stdout)
		return uerr.ExitOK

	case "init":
		return cmdInit(ctx, g, rest, stdout, stderr)
	case "status":
		return cmdStatus(ctx, g, stdout, stderr)
	case "keygen":
		return cmdKeygen(g, rest, stdout, stderr)
	case "resource":
		return cmdResource(ctx, g, rest, stdout, stderr)
	case "checkpoint":
		return cmdCheckpoint(ctx, g, rest, stdout, stderr)
	case "gc":
		return cmdGC(ctx, g, rest, stdout, stderr)
	case "history":
		return cmdHistory(ctx, g, rest, stdout, stderr)
	case "recovery":
		return cmdRecovery(ctx, g, rest, stdout, stderr)
	case "tx":
		return cmdTx(ctx, g, rest, stdout, stderr)
	case "policy":
		return cmdPolicy(ctx, g, rest, stdout, stderr)
	case "agent":
		return cmdAgent(ctx, g, rest, passthrough, stdout, stderr)
	case "audit":
		return cmdAudit(ctx, g, rest, stdout, stderr)
	case "doctor":
		return cmdDoctor(ctx, g, rest, stdout, stderr)
	case "serve":
		return cmdServe(ctx, g, rest, stdout, stderr)
	case "mcp":
		return cmdMCP(ctx, g, rest, stdin, stdout, stderr)
	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown command %q (run 'ure help')", cmd))
	}
}

func stripGlobalFlags(args []string) (globalOpts, []string, error) {
	var g globalOpts
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			g.jsonOut = true
		case a == "--quiet" || a == "-q":
			g.quiet = true
		case a == "--verbose" || a == "-v":
			g.verbose = true
		case a == "--storage":
			if i+1 >= len(args) {
				return g, nil, uerr.InvalidInput("--storage requires a directory argument")
			}
			i++
			g.storage = args[i]
		case strings.HasPrefix(a, "--storage="):
			g.storage = strings.TrimPrefix(a, "--storage=")
		default:
			out = append(out, a)
		}
	}
	if g.storage == "" {
		if env := os.Getenv("URE_STORAGE"); env != "" {
			g.storage = env
		} else {
			g.storage = config.DefaultStorage
		}
	}
	return g, out, nil
}

// reorderFlags moves flags before positional args so Go's stdlib flag.FlagSet parses both styles seamlessly.
func reorderFlags(args []string, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if !strings.Contains(a, "=") && !boolFlags[strings.TrimLeft(a, "-")] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, a)
		}
	}
	return append(flags, pos...)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func openEngine(ctx context.Context, g globalOpts) (*engine.Engine, error) {
	eng, err := engine.Open(ctx, g.storage)
	if err == nil && !eng.Cipher.Enabled() && eng.Cipher.HasKey() && !g.quiet {
		fmt.Fprintf(os.Stderr, "warning: an encryption key is set, but workspace %s stores its data unencrypted (cipher=none)\n", eng.Layout.Root)
	}
	return eng, err
}

// autoInitCipher encrypts the new workspace whenever a key was supplied: someone who sets one
// expects it to be used.
func autoInitCipher() string {
	for _, name := range []string{"URE_PASSPHRASE", "URE_MASTER_KEY", "URE_MASTER_KEY_FILE"} {
		if os.Getenv(name) != "" {
			return crypto.CipherAES256GCM
		}
	}
	return crypto.CipherNone
}

func cmdInit(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("init")
	hashAlgo := fs.String("hash", "", "hash algorithm (sha256|blake2b-256); default sha256")
	cipher := fs.String("cipher", "", "AEAD cipher (none|aes-256-gcm|xchacha20-poly1305); default aes-256-gcm when a key is set, else none")
	comp := fs.String("compression", "", "chunk compression (zstd|none); default zstd")
	retain := fs.Int("retain-count", 10, "default retain count")
	symPol := fs.String("symlink-policy", config.SymlinkDeny, "symlink policy (deny|preserve)")
	pgDSN := fs.String("postgres-dsn", "", "optional PostgreSQL metadata DSN")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	if _, serr := os.Stat(config.NewLayout(g.storage).ConfigPath()); *cipher == "" && os.IsNotExist(serr) {
		*cipher = autoInitCipher()
	}
	eng, err := engine.Init(ctx, engine.InitOptions{
		StorageDir:    g.storage,
		HashAlgo:      *hashAlgo,
		Cipher:        *cipher,
		Compression:   *comp,
		RetainCount:   *retain,
		SymlinkPolicy: *symPol,
		PostgresDSN:   *pgDSN,
	})
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()
	st, err := eng.Status(ctx)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	if g.jsonOut {
		return emitJSON(stdout, st)
	}
	fmt.Fprintf(stdout, "Initialized URE workspace at %s (hash=%s, cipher=%s, compression=%s)\n",
		st.StorageDir, st.HashAlgo, st.Cipher, st.Compression)
	return uerr.ExitOK
}

func cmdStatus(ctx context.Context, g globalOpts, stdout, stderr io.Writer) int {
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()
	st, err := eng.Status(ctx)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	if g.jsonOut {
		return emitJSON(stdout, st)
	}
	fmt.Fprintf(stdout, "URE %s\n", st.Version)
	fmt.Fprintf(stdout, "  Storage:     %s\n", st.StorageDir)
	fmt.Fprintf(stdout, "  Backends:    meta=%s cas=%s\n", st.MetadataBackend, st.CASBackend)
	fmt.Fprintf(stdout, "  Crypto:      hash=%s cipher=%s compression=%s\n", st.HashAlgo, st.Cipher, st.Compression)
	fmt.Fprintf(stdout, "  Counts:      resources=%d checkpoints=%d audit=%d active_tx=%d pending_ops=%d\n",
		st.ResourceCount, st.CheckpointCount, st.AuditEntries, st.ActiveTxCount, st.PendingOps)
	fmt.Fprintf(stdout, "  Healthy:     %t\n", st.Healthy)
	return uerr.ExitOK
}

func cmdKeygen(g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keygen")
	outDir := fs.String("out-dir", "", "output directory for ed25519.key and ed25519.pub")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	dir := *outDir
	if dir == "" {
		dir = config.NewLayout(g.storage).KeysDir()
	}
	priv, pub, fp, err := crypto.GenerateEd25519Keypair(dir)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	res := map[string]string{
		"private_key": priv,
		"public_key":  pub,
		"fingerprint": fp,
	}
	if g.jsonOut {
		return emitJSON(stdout, res)
	}
	fmt.Fprintf(stdout, "Generated Ed25519 keypair:\n  Private: %s (0600)\n  Public:  %s (0644)\n  FP:      %s\n", priv, pub, fp)
	return uerr.ExitOK
}

func cmdResource(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("resource subcommand required (add|remove|list)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "add":
		fs := newFlagSet("resource add")
		id := fs.String("id", "", "resource id")
		kind := fs.String("kind", "", "resource kind (file|directory|sqlite|postgres|custom)")
		path := fs.String("path", "", "resource path")
		dsn := fs.String("dsn", "", "database DSN for postgres")
		var excludes stringSlice
		fs.Var(&excludes, "exclude", "exclude glob pattern (repeatable)")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		res, err := eng.AddResource(ctx, meta.Resource{
			ID:       *id,
			Kind:     *kind,
			Path:     *path,
			Excludes: excludes,
			DSN:      *dsn,
		}, "", "cli")
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, engine.RedactResource(*res))
		}
		fmt.Fprintf(stdout, "Registered resource %s (%s) -> %s\n", res.ID, res.Kind, res.Path)
		return uerr.ExitOK

	case "remove":
		if len(rest) < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("resource remove requires <id>"))
		}
		if err := eng.RemoveResource(ctx, rest[0], "", "cli"); err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, map[string]string{"deleted": rest[0]})
		}
		fmt.Fprintf(stdout, "Removed resource %s\n", rest[0])
		return uerr.ExitOK

	case "list":
		list, err := eng.ListResourcesRedacted(ctx)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, list)
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tKIND\tPATH\tEXCLUDES")
		for _, r := range list {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.Kind, r.Path, strings.Join(r.Excludes, ","))
		}
		_ = tw.Flush()
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown resource subcommand %q", sub))
	}
}

func cmdCheckpoint(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint subcommand required (create|list|inspect|diff|verify|tag|prune|delete)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "create":
		fs := newFlagSet("checkpoint create")
		label := fs.String("label", "", "checkpoint label")
		parent := fs.String("parent", "", "parent checkpoint id for incremental capture")
		signKey := fs.String("sign-key", "", "Ed25519 private key path to sign manifest")
		wormHours := fs.Int("worm-hours", 0, "WORM retention lock hours")
		var tagsRaw, resourceIDs stringSlice
		fs.Var(&resourceIDs, "resource", "capture only this resource id (repeatable)")
		fs.Var(&tagsRaw, "tag", "tag k=v (repeatable)")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		tags, terr := parseTags(tagsRaw)
		if terr != nil {
			return emitErr(g, stdout, stderr, terr)
		}
		rec, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{
			Label:       *label,
			Tags:        tags,
			ParentID:    *parent,
			SignKeyPath: *signKey,
			WormHours:   *wormHours,
			ResourceIDs: resourceIDs,
			Actor:       "cli",
		})
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "Created checkpoint %s (files=%d, chunks=%d, logical=%d, stored=%d, dedup=%.2fx, signed=%t, merkle=%s)\n",
			rec.ID, rec.FileCount, rec.ChunkCount, rec.LogicalBytes, rec.StoredBytes, rec.DedupRatio, rec.Signed, rec.MerkleRoot)
		return uerr.ExitOK

	case "list":
		list, err := eng.Checkpoints.List(ctx)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, list)
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tLABEL\tFILES\tLOGICAL\tSTORED\tDEDUP\tSIGNED\tCREATED")
		for _, c := range list {
			fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\t%.2fx\t%t\t%s\n",
				c.ID, c.Label, c.FileCount, c.LogicalBytes, c.StoredBytes, c.DedupRatio, c.Signed, c.CreatedAt)
		}
		_ = tw.Flush()
		return uerr.ExitOK

	case "inspect":
		if len(rest) < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint inspect requires <id>"))
		}
		res, err := eng.Checkpoints.Inspect(ctx, rest[0])
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, res)
		}
		fmt.Fprintf(stdout, "Checkpoint: %s\n  Label:   %s\n  Parent:  %s\n  Merkle:  %s\n  Files:   %d\n  Chunks:  %d\n  Entropy: %.4f\n  Signed:  %t\n  WORM:    %s\n",
			res.Record.ID, res.Record.Label, res.Record.ParentID, res.Record.MerkleRoot,
			res.Record.FileCount, res.Record.ChunkCount, res.Record.AvgEntropy, res.Record.Signed, res.Record.WormRetainUntil)
		return uerr.ExitOK

	case "diff":
		if len(rest) < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint diff requires <base-id> [target-id|working]"))
		}
		target := "working"
		if len(rest) >= 2 {
			target = rest[1]
		}
		rep, err := eng.Checkpoints.Diff(ctx, rest[0], target)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Diff %s -> %s: +%d ~%d -%d (bytes=%+d, entropy_delta=%+.4f, blast_radius=%.2f, spike=%t)\n",
			rep.BaseID, rep.TargetID, len(rep.Added), len(rep.Modified), len(rep.Deleted),
			rep.BytesDelta, rep.EntropyDelta, rep.BlastRadiusScore, rep.EntropySpikeDetected)
		for _, e := range rep.Added {
			fmt.Fprintf(stdout, "  A %s (%d B)\n", e.RelPath, e.BytesAfter)
		}
		for _, e := range rep.Modified {
			fmt.Fprintf(stdout, "  M %s (%d -> %d B, dH=%+.4f)\n", e.RelPath, e.BytesBefore, e.BytesAfter, e.EntropyDelta)
		}
		for _, e := range rep.Deleted {
			fmt.Fprintf(stdout, "  D %s (%d B)\n", e.RelPath, e.BytesBefore)
		}
		return uerr.ExitOK

	case "verify":
		fs := newFlagSet("checkpoint verify")
		pubKey := fs.String("pub-key", "", "Ed25519 public key path")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint verify requires <id>"))
		}
		rep, err := eng.VerifyCheckpoint(ctx, fs.Arg(0), *pubKey)
		if err != nil {
			if g.jsonOut && rep != nil {
				_ = emitJSON(stdout, uerr.WithReport(rep, err))
				return uerr.ExitCodeFor(err)
			}
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Verified %s: valid=true merkle=%t files=%d chunks=%d\n",
			rep.CheckpointID, rep.MerkleValid, rep.VerifiedFiles, rep.VerifiedChunks)
		return uerr.ExitOK

	case "tag":
		if len(rest) < 2 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint tag requires <id> <k=v>..."))
		}
		tags, terr := parseTags(rest[1:])
		if terr != nil {
			return emitErr(g, stdout, stderr, terr)
		}
		var rec *meta.CheckpointRecord
		err := eng.WithWriteLock(func() error {
			var uerr error
			rec, uerr = eng.Checkpoints.Tag(ctx, rest[0], tags, "", "cli")
			return uerr
		})
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rec)
		}
		fmt.Fprintf(stdout, "Updated tags for %s\n", rec.ID)
		return uerr.ExitOK

	case "prune":
		fs := newFlagSet("checkpoint prune")
		dryRun := fs.Bool("dry-run", false, "list what the retention policy would delete")
		yes := fs.Bool("yes", false, "confirm deletion")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"dry-run": true, "yes": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if !*yes && !*dryRun {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint prune requires --yes (or --dry-run to preview)"))
		}
		var rep *checkpoint.PruneReport
		err := eng.WithWriteLock(func() error {
			var perr error
			rep, perr = eng.Checkpoints.Prune(ctx, *dryRun, "", "cli")
			return perr
		})
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Prune (dry_run=%t): pruned=%d kept=%d protected=%d\n", rep.DryRun, len(rep.Pruned), rep.Kept, len(rep.Protected))
		for _, id := range rep.Pruned {
			fmt.Fprintf(stdout, "  D %s\n", id)
		}
		for id, why := range rep.Protected {
			fmt.Fprintf(stdout, "  K %s (%s)\n", id, why)
		}
		return uerr.ExitOK

	case "delete":
		fs := newFlagSet("checkpoint delete")
		yes := fs.Bool("yes", false, "confirm deletion")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"yes": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint delete requires <id>"))
		}
		if !*yes {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("checkpoint delete requires --yes confirmation flag"))
		}
		id := fs.Arg(0)
		err := eng.WithWriteLock(func() error {
			return eng.Checkpoints.Delete(ctx, id, "", "cli")
		})
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, map[string]string{"deleted": id})
		}
		fmt.Fprintf(stdout, "Deleted checkpoint %s\n", id)
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown checkpoint subcommand %q", sub))
	}
}

func cmdGC(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("gc")
	dryRun := fs.Bool("dry-run", false, "preview orphaned chunks without deleting")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"dry-run": true})); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	var rep *checkpoint.GCReport
	err = eng.WithWriteLock(func() error {
		var gerr error
		rep, gerr = eng.Checkpoints.GC(ctx, *dryRun, "", "cli")
		return gerr
	})
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	if g.jsonOut {
		return emitJSON(stdout, rep)
	}
	fmt.Fprintf(stdout, "GC (dry_run=%t): total=%d live=%d orphaned=%d deleted=%d protected_worm=%d\n",
		rep.DryRun, rep.TotalChunks, rep.LiveChunks, rep.OrphanedChunks, rep.DeletedChunks, rep.ProtectedWORM)
	return uerr.ExitOK
}

func cmdHistory(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("history")
	limit := fs.Int("limit", 50, "maximum operations to display")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	ops, err := eng.Store.ListOperations(ctx, *limit)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	if g.jsonOut {
		return emitJSON(stdout, ops)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "OP_ID\tKIND\tSTATE\tTARGET\tSAFETY\tSTARTED")
	for _, op := range ops {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			op.OpID, op.Kind, op.State, op.TargetCheckpointID, op.PreRecoveryCheckpointID, op.StartedAt)
	}
	_ = tw.Flush()
	return uerr.ExitOK
}

func cmdRecovery(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("recovery subcommand required (plan|execute|rehearsal)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "plan":
		if len(rest) < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("recovery plan requires <id>"))
		}
		rep, err := eng.Recovery.Plan(ctx, rest[0])
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Recovery Plan for %s (%s)\n  Policy Allowed: %t (%s)\n  Requires Approval: %t\n  Blast Radius: %.2f\n  Files: +%d ~%d -%d\n",
			rep.CheckpointID, rep.Label, rep.PolicyAllowed, rep.PolicyReason, rep.RequiresApproval,
			rep.Diff.BlastRadiusScore, len(rep.Diff.Added), len(rep.Diff.Modified), len(rep.Diff.Deleted))
		return uerr.ExitOK

	case "execute":
		fs := newFlagSet("recovery execute")
		approve := fs.Bool("approve", false, "explicit policy approval")
		skipSafety := fs.Bool("skip-safety", false, "skip pre-recovery safety checkpoint")
		pubKey := fs.String("pub-key", "", "Ed25519 public key path")
		var hHTTP, hTCP, hSQLite stringSlice
		fs.Var(&hHTTP, "health-http", "HTTP health probe URL (repeatable)")
		fs.Var(&hTCP, "health-tcp", "TCP health probe host:port (repeatable)")
		fs.Var(&hSQLite, "health-sqlite", "SQLite PRAGMA integrity_check probe path (repeatable)")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"approve": true, "skip-safety": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("recovery execute requires <id>"))
		}
		probes := buildProbes(hHTTP, hTCP, hSQLite)
		rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
			CheckpointID: fs.Arg(0),
			Approve:      *approve,
			SkipSafety:   *skipSafety,
			HealthProbes: probes,
			PubKeyPath:   *pubKey,
			Actor:        "cli",
		})
		if err != nil {
			if g.jsonOut && rep != nil {
				_ = emitJSON(stdout, map[string]any{
					"report": rep,
					"error":  map[string]any{"code": uerr.CodeFor(err), "message": err.Error()},
				})
				return uerr.ExitCodeFor(err)
			}
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Recovery %s %s (target=%s, safety=%s, restored=%d, deleted=%d, %dms)\n",
			rep.OpID, rep.State, rep.TargetCheckpointID, rep.PreRecoveryCheckpointID,
			rep.FilesRestored, rep.FilesDeleted, rep.DurationMS)
		return uerr.ExitOK

	case "rehearsal":
		fs := newFlagSet("recovery rehearsal")
		keep := fs.Bool("keep-sandbox", false, "retain temporary sandbox directory")
		pubKey := fs.String("pub-key", "", "Ed25519 public key that must have signed the checkpoint")
		var hHTTP, hSQLite stringSlice
		fs.Var(&hHTTP, "health-http", "HTTP health probe URL (repeatable)")
		fs.Var(&hSQLite, "health-sqlite", "SQLite integrity probe path (repeatable)")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"keep-sandbox": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("recovery rehearsal requires <id>"))
		}
		probes := buildProbes(hHTTP, nil, hSQLite)
		rep, err := eng.Recovery.Rehearse(ctx, recovery.RehearseOptions{
			CheckpointID: fs.Arg(0),
			KeepSandbox:  *keep,
			HealthProbes: probes,
			PubKeyPath:   *pubKey,
		})
		if err != nil {
			if g.jsonOut && rep != nil {
				_ = emitJSON(stdout, uerr.WithReport(rep, err))
				return uerr.ExitCodeFor(err)
			}
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, rep)
		}
		fmt.Fprintf(stdout, "Rehearsal PASSED for %s: files=%d sqlite=%d bytes=%d rto=%dms throughput=%.2fMB/s cert=%s\n",
			rep.CheckpointID, rep.VerifiedFiles, rep.SQLiteChecks, rep.TotalBytes, rep.MeasuredRTOMS, rep.ThroughputMBPS, rep.CertificateHash)
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown recovery subcommand %q", sub))
	}
}

func cmdTx(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("tx subcommand required (begin|compensate|commit|abort|list)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "begin":
		fs := newFlagSet("tx begin")
		label := fs.String("label", "", "transaction label")
		idem := fs.String("idempotency-key", "", "optional idempotency key")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		var tx *meta.TransactionRecord
		err := eng.WithWriteLock(func() error {
			var terr error
			tx, terr = eng.Saga.Begin(ctx, *label, *idem, "", "cli")
			return terr
		})
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, tx)
		}
		fmt.Fprintf(stdout, "Started transaction %s (baseline=%s, status=%s)\n", tx.ID, tx.BaselineCheckpointID, tx.Status)
		return uerr.ExitOK

	case "compensate":
		fs := newFlagSet("tx compensate")
		name := fs.String("name", "", "compensation step name")
		kind := fs.String("kind", "", "compensation kind (http|file_delete|sql)")
		target := fs.String("target", "", "URL or path")
		method := fs.String("method", "POST", "HTTP method")
		payload := fs.String("payload", "", "JSON body or SQL statement")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("tx compensate requires <tx-id>"))
		}
		c, err := eng.AddCompensation(ctx, fs.Arg(0), *name, *kind, *target, *method, *payload, "", "cli")
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, c)
		}
		fmt.Fprintf(stdout, "Added compensation #%d (%s, kind=%s) to %s\n", c.Seq, c.Name, c.Kind, c.TxID)
		return uerr.ExitOK

	case "commit":
		if len(rest) < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("tx commit requires <tx-id>"))
		}
		tx, err := eng.CommitTransaction(ctx, rest[0], "", "cli")
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, tx)
		}
		fmt.Fprintf(stdout, "Committed transaction %s\n", tx.ID)
		return uerr.ExitOK

	case "abort":
		fs := newFlagSet("tx abort")
		approve := fs.Bool("approve", false, "explicit policy approval")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"approve": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if fs.NArg() < 1 {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("tx abort requires <tx-id>"))
		}
		var res *saga.AbortResult
		err := eng.WithWriteLock(func() error {
			var aerr error
			res, aerr = eng.Saga.Abort(ctx, fs.Arg(0), *approve, "", "cli")
			return aerr
		})
		if err != nil {
			if g.jsonOut && res != nil {
				_ = emitJSON(stdout, uerr.WithReport(res, err))
				return uerr.ExitCodeFor(err)
			}
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, res)
		}
		fmt.Fprintf(stdout, "Aborted transaction %s (compensations executed LIFO + baseline restored)\n", fs.Arg(0))
		return uerr.ExitOK

	case "list":
		list, err := eng.Saga.List(ctx)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, list)
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tLABEL\tSTATUS\tBASELINE\tCREATED")
		for _, tx := range list {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", tx.ID, tx.Label, tx.Status, tx.BaselineCheckpointID, tx.CreatedAt)
		}
		_ = tw.Flush()
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown tx subcommand %q", sub))
	}
}

func cmdPolicy(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("policy subcommand required (show|set)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "show":
		p, err := eng.Policy.Get(ctx)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, p)
		}
		fmt.Fprintf(stdout, "Policy:\n  require_approval:        %t\n  max_recoveries_per_hour: %d\n  retain_count:            %d\n  retain_max_age_hours:    %d\n  require_signed:          %t\n  max_entropy_delta:       %.3f\n  immutable_globs:         %s\n",
			p.RequireApproval, p.MaxRecoveriesPerHr, p.RetainCount, p.RetainMaxAgeHours, p.RequireSigned, p.MaxEntropyDelta, strings.Join(p.ImmutableGlobs, ", "))
		return uerr.ExitOK

	case "set":
		p, err := eng.Policy.Get(ctx)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		fs := newFlagSet("policy set")
		var reqApproval, reqSigned string
		maxRec := fs.Int("max-recoveries-per-hour", p.MaxRecoveriesPerHr, "max recoveries per hour")
		retain := fs.Int("retain-count", p.RetainCount, "retention count")
		maxAge := fs.Int("retain-max-age-hours", p.RetainMaxAgeHours, "retention max age hours")
		maxEnt := fs.Float64("max-entropy-delta", p.MaxEntropyDelta, "max entropy delta threshold")
		var immGlobs stringSlice
		fs.StringVar(&reqApproval, "require-approval", "", "true|false")
		fs.StringVar(&reqSigned, "require-signed", "", "true|false")
		fs.Var(&immGlobs, "immutable-glob", "immutable glob pattern (repeatable, replaces the current list)")
		clearGlobs := fs.Bool("clear-immutable-globs", false, "remove every immutable glob")
		if err := fs.Parse(reorderFlags(rest, map[string]bool{"clear-immutable-globs": true})); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if reqApproval != "" {
			b, berr := parseBoolStr(reqApproval)
			if berr != nil {
				return emitErr(g, stdout, stderr, berr)
			}
			p.RequireApproval = b
		}
		if reqSigned != "" {
			b, berr := parseBoolStr(reqSigned)
			if berr != nil {
				return emitErr(g, stdout, stderr, berr)
			}
			p.RequireSigned = b
		}
		p.MaxRecoveriesPerHr = *maxRec
		p.RetainCount = *retain
		p.RetainMaxAgeHours = *maxAge
		p.MaxEntropyDelta = *maxEnt
		if len(immGlobs) > 0 && *clearGlobs {
			return emitErr(g, stdout, stderr, uerr.InvalidInput("--immutable-glob and --clear-immutable-globs exclude each other"))
		}
		if len(immGlobs) > 0 || *clearGlobs {
			p.ImmutableGlobs = immGlobs
		}
		if err := eng.SetPolicy(ctx, *p, "", "cli"); err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		updated, _ := eng.Policy.Get(ctx)
		if g.jsonOut {
			return emitJSON(stdout, updated)
		}
		fmt.Fprintf(stdout, "Updated workspace policy\n")
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown policy subcommand %q", sub))
	}
}

func cmdAgent(ctx context.Context, g globalOpts, args, passthrough []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "guard" {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("expected 'ure agent guard ... -- <cmd>'"))
	}
	fs := newFlagSet("agent guard")
	label := fs.String("label", "agent-run", "guard session label")
	maxDel := fs.Int("max-deleted", -1, "max allowed deleted files (-1 unlimited)")
	maxEnt := fs.Float64("max-entropy-delta", 0, "max allowed Shannon entropy delta")
	autoRevertStr := fs.String("auto-revert", "true", "auto-revert on violation (true|false)")
	var denyGlobs stringSlice
	fs.Var(&denyGlobs, "deny-glob", "forbidden glob pattern (repeatable)")
	if err := fs.Parse(reorderFlags(args[1:], nil)); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	if len(passthrough) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("agent guard requires a command after '--'"))
	}
	autoRevert, berr := parseBoolStr(*autoRevertStr)
	if berr != nil {
		return emitErr(g, stdout, stderr, berr)
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	var rep *agent.GuardReport
	err = eng.WithWriteLock(func() error {
		var rerr error
		rep, rerr = eng.Agent.Run(ctx, agent.GuardOptions{
			Label:           *label,
			DenyGlobs:       denyGlobs,
			MaxDeleted:      *maxDel,
			MaxEntropyDelta: *maxEnt,
			AutoRevert:      autoRevert,
			Command:         passthrough[0],
			Args:            passthrough[1:],
			CaptureOutput:   g.jsonOut,
			Actor:           "cli-agent-guard",
		})
		return rerr
	})
	if g.jsonOut && rep != nil {
		if err != nil {
			_ = emitJSON(stdout, uerr.WithReport(rep, err))
			return uerr.ExitCodeFor(err)
		}
		_ = emitJSON(stdout, rep)
		return rep.CommandExitCode
	}
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	fmt.Fprintf(stdout, "Agent guard passed (baseline=%s, cmd_exit=%d, blast_radius=%.2f, %dms)\n",
		rep.BaselineCheckpointID, rep.CommandExitCode, rep.Diff.BlastRadiusScore, rep.DurationMS)
	return rep.CommandExitCode
}

func cmdAudit(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("audit subcommand required (list|verify|export)"))
	}
	sub := args[0]
	rest := args[1:]
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	switch sub {
	case "list":
		fs := newFlagSet("audit list")
		limit := fs.Int("limit", 100, "max entries")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		entries, err := eng.Audit.List(ctx, *limit)
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, entries)
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "SEQ\tEVENT\tACTOR\tTIMESTAMP\tHASH")
		for _, e := range entries {
			h := e.EntryHash
			if len(h) > 16 {
				h = h[:16]
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s...\n", e.Seq, e.EventType, e.Actor, e.Timestamp, h)
		}
		_ = tw.Flush()
		return uerr.ExitOK

	case "verify":
		fs := newFlagSet("audit verify")
		expectHead := fs.String("expect-head", "", "head hash noted earlier; fails when the ledger no longer contains it")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		res, err := eng.Audit.VerifyChainFrom(ctx, *expectHead)
		if g.jsonOut {
			_ = emitJSON(stdout, res)
			if err != nil {
				return uerr.ExitCodeFor(err)
			}
			return uerr.ExitOK
		}
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		fmt.Fprintf(stdout, "Audit chain valid: entries=%d head=%s\n", res.Entries, res.HeadHash)
		return uerr.ExitOK

	case "export":
		fs := newFlagSet("audit export")
		outPath := fs.String("out", "", "output JSONL file path (defaults to stdout)")
		if err := fs.Parse(reorderFlags(rest, nil)); err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		if *outPath == "" {
			if _, err := eng.Audit.ExportJSONL(ctx, stdout); err != nil {
				return emitErr(g, stdout, stderr, err)
			}
			return uerr.ExitOK
		}
		abs, err := filepath.Abs(*outPath)
		if err != nil {
			return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
		}
		f, err := os.Create(abs)
		if err != nil {
			return emitErr(g, stdout, stderr, uerr.IO("create export file", err))
		}
		n, err := eng.Audit.ExportJSONL(ctx, f)
		_ = f.Close()
		if err != nil {
			return emitErr(g, stdout, stderr, err)
		}
		if g.jsonOut {
			return emitJSON(stdout, map[string]any{"out": abs, "entries": n})
		}
		fmt.Fprintf(stdout, "Exported %d audit entries to %s\n", n, abs)
		return uerr.ExitOK

	default:
		return emitErr(g, stdout, stderr, uerr.InvalidInputf("unknown audit subcommand %q", sub))
	}
}

func cmdDoctor(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor")
	heal := fs.Bool("heal", false, "reconcile torn WAIJ journals and remove orphan staging dirs")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"heal": true})); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	var rep *recovery.DoctorReport
	err = eng.WithWriteLock(func() error {
		var derr error
		rep, derr = eng.Recovery.Doctor(ctx, *heal, "", "cli")
		return derr
	})
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	exit := uerr.ExitOK
	if !rep.Healthy {
		exit = uerr.ExitGeneral
	}
	if g.jsonOut {
		if c := emitJSON(stdout, rep); c != uerr.ExitOK {
			return c
		}
		return exit
	}
	fmt.Fprintf(stdout, "Doctor: healthy=%t healed=%t findings=%d\n", rep.Healthy, rep.Healed, len(rep.Findings))
	for _, f := range rep.Findings {
		fmt.Fprintf(stdout, "  [%s] op=%s state=%s action=%s %s\n", f.Kind, f.OpID, f.State, f.ActionTaken, f.Details)
	}
	return exit
}

func cmdServe(ctx context.Context, g globalOpts, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("serve")
	addr := fs.String("addr", "127.0.0.1:8420", "listen address (loopback default)")
	tokenEnv := fs.String("token-env", "URE_API_TOKEN", "environment variable containing bearer token")
	tlsCert := fs.String("tls-cert", "", "TLS certificate path")
	tlsKey := fs.String("tls-key", "", "TLS private key path")
	autoInit := fs.Bool("init", false, "initialize the workspace with defaults if it does not exist yet")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"init": true})); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("--tls-cert and --tls-key must be given together"))
	}
	if *autoInit {
		if _, serr := os.Stat(config.NewLayout(g.storage).ConfigPath()); os.IsNotExist(serr) {
			created, ierr := engine.Init(ctx, engine.InitOptions{StorageDir: g.storage, Cipher: autoInitCipher()})
			if ierr != nil {
				return emitErr(g, stdout, stderr, ierr)
			}
			_ = created.Close()
		}
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	if host, _, herr := net.SplitHostPort(*addr); herr == nil && *tlsCert == "" && host != "localhost" {
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			fmt.Fprintf(stderr, "warning: serving plain HTTP on %s; the API token travels unencrypted unless a TLS proxy is in front (or use --tls-cert/--tls-key)\n", *addr)
		}
	}
	defer eng.Close()

	tok, err := eng.ResolveAPIToken(*tokenEnv)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	srv := server.New(eng, server.Options{Addr: *addr, Token: tok})

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if !g.quiet && !g.jsonOut {
		fmt.Fprintf(stderr, "URE HTTP REST v1 listening on %s (token loaded from %s or %s)\n",
			*addr, *tokenEnv, eng.Layout.TokenPath())
	}
	if err := srv.ListenAndServe(*tlsCert, *tlsKey); err != nil && !strings.Contains(err.Error(), "Server closed") {
		return emitErr(g, stdout, stderr, uerr.IO("HTTP server failed", err))
	}
	return uerr.ExitOK
}

func cmdMCP(ctx context.Context, g globalOpts, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "serve" {
		return emitErr(g, stdout, stderr, uerr.InvalidInput("expected 'ure mcp serve'"))
	}
	fs := newFlagSet("mcp serve")
	allowApprove := fs.Bool("allow-approve", false, "let the connected agent approve recoveries and skip safety checkpoints")
	if err := fs.Parse(reorderFlags(args[1:], map[string]bool{"allow-approve": true})); err != nil {
		return emitErr(g, stdout, stderr, uerr.InvalidInput(err.Error()))
	}
	eng, err := openEngine(ctx, g)
	if err != nil {
		return emitErr(g, stdout, stderr, err)
	}
	defer eng.Close()

	srv := mcp.NewServer(eng)
	if *allowApprove {
		srv.AllowApproval()
	}
	if err := srv.Serve(ctx, stdin, stdout); err != nil && err != context.Canceled {
		return emitErr(g, stdout, stderr, uerr.IO("MCP stdio loop failed", err))
	}
	return uerr.ExitOK
}

func parseTags(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		idx := strings.IndexByte(p, '=')
		if idx <= 0 {
			return nil, uerr.InvalidInputf("invalid tag %q (expected key=value)", p)
		}
		out[p[:idx]] = p[idx+1:]
	}
	return out, nil
}

func parseBoolStr(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	default:
		return false, uerr.InvalidInputf("invalid boolean %q (expected true or false)", s)
	}
}

func buildProbes(httpURLs, tcpAddrs, sqlitePaths []string) []health.Probe {
	var probes []health.Probe
	for _, u := range httpURLs {
		probes = append(probes, health.Probe{Kind: "http", Target: u, TimeoutMS: 5000})
	}
	for _, a := range tcpAddrs {
		probes = append(probes, health.Probe{Kind: "tcp", Target: a, TimeoutMS: 3000})
	}
	for _, p := range sqlitePaths {
		probes = append(probes, health.Probe{Kind: "sqlite", Target: p, TimeoutMS: 5000})
	}
	return probes
}

func emitJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return uerr.ExitGeneral
	}
	return uerr.ExitOK
}

func emitErr(g globalOpts, stdout, stderr io.Writer, err error) int {
	code := uerr.ExitCodeFor(err)
	if g.jsonOut {
		enc := json.NewEncoder(stdout)
		_ = enc.Encode(map[string]any{
			"error": map[string]any{
				"code":      uerr.CodeFor(err),
				"message":   err.Error(),
				"exit_code": code,
			},
		})
		return code
	}
	fmt.Fprintf(stderr, "error [%s]: %s\n", uerr.CodeFor(err), err.Error())
	return code
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Universal Recovery Engine (URE) "+version.Version+`

Global flags: --storage <dir>  --json  --quiet  --verbose

Commands:
  init       Initialize a URE workspace
  status     Show workspace status and backend info
  keygen     Generate Ed25519 signing keypair
  resource   add | remove | list protected resources
  checkpoint create | list | inspect | diff | verify | tag | delete | prune
  gc         Safe mark-and-sweep CAS garbage collection
  history    List WAIJ recovery operation history
  recovery   plan | execute | rehearsal
  tx         begin | compensate | commit | abort | list
  policy     show | set safety, retention & entropy guardrails
  agent      guard -- <cmd> [args...]
  audit      list | verify | export tamper-evident ledger
  doctor     Detect and --heal interrupted WAIJ operations
  serve      Start authenticated HTTP REST v1 daemon
  mcp        serve (JSON-RPC 2.0 stdio server)
  version    Print version information`)
}
