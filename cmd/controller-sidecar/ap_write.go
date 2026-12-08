package main

// ap-write: the operator/agent entry to the maintainer-approved AP write path
// (AGENTS.md "Write access"). One allowlisted change per invocation (the AP's
// indicator LED), DRY RUN unless -apply, full backup first, read-back
// verified, reverted on failure, audit-logged.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/alexpitcher/controller-sidecar/internal/config"
	"github.com/alexpitcher/controller-sidecar/internal/writeguard"
)

type apWriteOpts struct {
	ConfigPath          string
	Ack                 bool
	Set                 string // led=on|off, or radio=<band>:<setting>=<value>
	AcceptRadioOverride bool
	Apply               bool
	RevertAfter         time.Duration
	AuditLog            string
	BackupDir           string
	Wait                time.Duration
}

func apWriteMain(args []string, out io.Writer) error {
	var o apWriteOpts
	fs := flag.NewFlagSet("ap-write", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.ConfigPath, "config", "", "config file with sources.mist enabled")
	fs.BoolVar(&o.Ack, ackWriteAccess, false, "confirm the maintainer approved WRITING to this AP (AGENTS.md Write access)")
	fs.StringVar(&o.Set, "set", "", "led=on|off, or radio=<band>:<setting>=<value> (band 24|5|6; setting channel|power|bandwidth|disabled; never auto: auto means leave the AP alone)")
	fs.BoolVar(&o.AcceptRadioOverride, "accept-radio-override", false, "owner accepts that a radio write creates a device-level radio_config the Mist API cannot delete (only needed when the AP has none for that setting)")
	fs.BoolVar(&o.Apply, "apply", false, "actually write (default: dry run)")
	fs.DurationVar(&o.RevertAfter, "revert-after", 0, "after a verified write, wait this long then restore the previous state")
	fs.StringVar(&o.AuditLog, "audit-log", "ap-write-audit.jsonl", "append-only audit log (0600)")
	fs.StringVar(&o.BackupDir, "backup-dir", "ap-write-backup", "directory (0700) for the full pre-write device backup (0600; holds identifiers: never commit it)")
	fs.DurationVar(&o.Wait, "wait", 90*time.Second, "how long to watch the AP's live stats for the new state (informational)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !o.Ack {
		return fmt.Errorf("refusing to write to a real AP without -%s", ackWriteAccess)
	}
	if o.ConfigPath == "" || o.Set == "" {
		return fmt.Errorf("-config and -set are required")
	}
	cfg, err := config.Load(o.ConfigPath)
	if err != nil {
		return err
	}
	return runAPWrite(context.Background(), cfg, o, out)
}

func parseAPSet(s string) (writeguard.APOp, error) {
	k, v, ok := strings.Cut(s, "=")
	if !ok {
		return writeguard.APOp{}, fmt.Errorf("-set must look like led=on|off")
	}
	if writeguard.APKind(k) != writeguard.KindLED {
		return writeguard.APOp{}, fmt.Errorf("-set kind %q is not allowlisted (led)", k)
	}
	return writeguard.APOp{Kind: writeguard.APKind(k), Value: v}, nil
}

// parseRadioSet reads radio=<band>:<setting>=<value>.
func parseRadioSet(s string) (writeguard.RadioOp, bool, error) {
	rest, ok := strings.CutPrefix(s, "radio=")
	if !ok {
		return writeguard.RadioOp{}, false, nil
	}
	bs, val, ok := strings.Cut(rest, "=")
	if !ok {
		return writeguard.RadioOp{}, true, fmt.Errorf("-set must look like radio=5:channel=36")
	}
	band, setting, ok := strings.Cut(bs, ":")
	if !ok {
		return writeguard.RadioOp{}, true, fmt.Errorf("-set must look like radio=5:channel=36")
	}
	return writeguard.RadioOp{Band: band, Setting: setting, Value: val}, true, nil
}

func runAPWrite(ctx context.Context, cfg *config.Config, o apWriteOpts, out io.Writer) error {
	if rop, isRadio, err := parseRadioSet(o.Set); isRadio {
		if err != nil {
			return err
		}
		return runAPRadioWrite(ctx, cfg, o, rop, out)
	}
	op, err := parseAPSet(o.Set)
	if err != nil {
		return err
	}
	if err := writeguard.ValidateAP(op); err != nil { // refuse before any network contact
		return err
	}
	s := cfg.Sources.Mist
	if !s.Enabled {
		return errors.New("sources.mist.enabled is false")
	}
	aw, err := apWritersFor(ctx, cfg, "led")
	if err != nil {
		return err
	}
	w := &writeguard.APWriter{L: aw.LED, Audit: o.AuditLog, Backup: o.BackupDir, Wait: o.Wait}
	if !o.Apply {
		w.Wait = 0
	}
	res := w.Do(ctx, op, !o.Apply)
	fmt.Fprintf(out, "%s: before=%s\n", op, res.Before)
	switch {
	case res.Err != nil:
		fmt.Fprintf(out, "FAILED: %v (applied=%v reverted=%v override-left=%v)\n", res.Err, res.Applied, res.Reverted, res.OverrideLeft)
		return res.Err
	case res.DryRun:
		fmt.Fprintf(out, "DRY RUN: would set the AP LED %s. Nothing was written. Add -apply to write.\n", op.Value)
		if !res.HadOverride {
			fmt.Fprintln(out, "NOTE: this AP has no device-level LED setting. Mist cannot delete one once it exists, so an apply (and its revert) leaves an explicit LED setting equal to the inherited one on the device; remove it in the Mist UI if you want the AP to inherit again.")
		}
		return nil
	}
	fmt.Fprintf(out, "APPLIED and verified by read-back; all other device settings unchanged=%v; backup written to %s\n", res.OthersUnchanged, res.BackupFile)
	if res.Effective != "" {
		fmt.Fprintf(out, "effective: %s\n", res.Effective)
	}
	if o.RevertAfter > 0 {
		fmt.Fprintf(out, "holding %s, then restoring...\n", o.RevertAfter)
		select {
		case <-ctx.Done():
		case <-time.After(o.RevertAfter):
		}
		rv := w.Revert(context.Background(), res)
		if rv.Err != nil {
			fmt.Fprintf(out, "REVERT FAILED: %v\n", rv.Err)
			return rv.Err
		}
		if rv.OverrideLeft {
			fmt.Fprintln(out, "restored the LED to its inherited value (verified), but Mist cannot delete a device-level setting: an explicit LED setting equal to the inherited value was left on the AP")
		} else {
			fmt.Fprintln(out, "restored the AP's previous device-level LED setting exactly (verified)")
		}
	}
	return nil
}

func runAPRadioWrite(ctx context.Context, cfg *config.Config, o apWriteOpts, op writeguard.RadioOp, out io.Writer) error {
	if err := writeguard.ValidateRadio(op); err != nil { // refuse before any network contact
		return err
	}
	s := cfg.Sources.Mist
	if !s.Enabled {
		return errors.New("sources.mist.enabled is false")
	}
	aw, err := apWritersFor(ctx, cfg, "radio")
	if err != nil {
		return err
	}
	w := &writeguard.RadioWriter{R: aw.Radio, Audit: o.AuditLog, Backup: o.BackupDir, AcceptOverrideLeft: o.AcceptRadioOverride}
	res := w.Do(ctx, op, !o.Apply)
	fmt.Fprintf(out, "%s: before=%s\n", op, res.Before)
	switch {
	case res.Err != nil:
		fmt.Fprintf(out, "FAILED: %v (applied=%v reverted=%v override-left=%v)\n", res.Err, res.Applied, res.Reverted, res.OverrideLeft)
		return res.Err
	case res.AlreadySet:
		fmt.Fprintln(out, "already set: nothing to do")
		return nil
	case res.DryRun:
		fmt.Fprintf(out, "DRY RUN: would set band %s %s to %s by writing the whole radio_config with that one value changed. Nothing was written. Add -apply to write. Changing a channel or power drops Wi-Fi clients on this AP.\n", op.Band, op.Setting, op.Value)
		return nil
	}
	fmt.Fprintf(out, "APPLIED and verified by read-back; all other device settings unchanged=%v; backup written to %s\n", res.OthersUnchanged, res.BackupFile)
	if o.RevertAfter > 0 {
		fmt.Fprintf(out, "holding %s, then restoring (a timer in THIS process, not a watchdog)...\n", o.RevertAfter)
		select {
		case <-ctx.Done():
		case <-time.After(o.RevertAfter):
		}
		rv := w.Revert(context.Background(), res)
		if rv.Err != nil {
			fmt.Fprintf(out, "REVERT FAILED: %v\n", rv.Err)
			return rv.Err
		}
		if rv.OverrideLeft {
			fmt.Fprintln(out, "restored and verified; the AP keeps a device-level radio_config with a neutral value for this setting (the Mist API cannot delete it)")
		} else {
			fmt.Fprintln(out, "restored the AP's previous radio_config exactly (verified)")
		}
	}
	return nil
}
