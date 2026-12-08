package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/alexpitcher/controller-sidecar/internal/capture"
)

// captureCheckMain verifies that every capture in a directory is safe to
// share. Findings never repeat the matched values.
func captureCheckMain(args []string, out io.Writer) error {
	reviewed := false
	if len(args) == 2 && args[0] == "-reviewed-full" {
		reviewed, args = true, args[1:]
	}
	if len(args) != 1 {
		return errors.New("usage: capture-check [-reviewed-full] <capture-dir>")
	}
	findings, n, err := capture.CheckWith(args[0], capture.Options{AllowFull: reviewed})
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("no capture-*.jsonl files in %s", args[0])
	}
	for _, f := range findings {
		fmt.Fprintln(out, f)
	}
	if len(findings) > 0 {
		return fmt.Errorf("%d finding(s): this capture is NOT safe to share", len(findings))
	}
	fmt.Fprintf(out, "%d capture file(s) passed the share-check: no real-looking MACs, addresses, keys or credentials\n", n)
	return nil
}

// captureCommandsMain lists every controller-to-device command that is not a
// plain noop, in time order, with the full body when the capture kept replies
// whole (lab -capture-full-replies). This is how the controller's command
// schema is documented (docs/14).
func captureCommandsMain(args []string, out io.Writer) error {
	if len(args) == 2 && args[0] == "-cfg-diff" {
		return captureCfgDiff(args[1], out)
	}
	if len(args) != 1 {
		return errors.New("usage: capture-commands [-cfg-diff] <capture-dir>")
	}
	files, _ := filepath.Glob(filepath.Join(args[0], "capture-*.jsonl"))
	if len(files) == 0 {
		return fmt.Errorf("no capture-*.jsonl files in %s", args[0])
	}
	sort.Strings(files)
	n := 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var l struct {
				T      int64           `json:"t_ms"`
				Device string          `json:"device"`
				Dir    string          `json:"dir"`
				Body   json.RawMessage `json:"body"`
			}
			if json.Unmarshal(sc.Bytes(), &l) != nil || l.Dir != "controller->device" {
				continue
			}
			var b map[string]any
			json.Unmarshal(l.Body, &b)
			typ, _ := b["_type"].(string)
			if typ == "noop" || typ == "" && b == nil {
				continue
			}
			var keys []string
			for k := range b {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			n++
			pretty, _ := json.MarshalIndent(b, "    ", "  ")
			fmt.Fprintf(out, "[%s] +%dms %s command=%q keys=%s\n    %s\n", filepath.Base(f), l.T, l.Device, typ, strings.Join(keys, ","), pretty)
		}
		fh.Close()
	}
	fmt.Fprintf(out, "%d non-noop controller command(s)\n", n)
	return nil
}

// cfgDiff compares two sanitized config texts (lists of lines): keys present
// only in cur are added, only in prev are removed, and keys whose value changed
// are listed as changes. Lines without "=" (section comments) are compared as
// whole lines. Order within each result follows the config's own order.
func cfgDiff(prev, cur []string) (added, removed, changed []string) {
	split := func(l string) (string, string, bool) { k, v, ok := strings.Cut(l, "="); return k, v, ok }
	pm := map[string]string{}
	for _, l := range prev {
		if k, v, ok := split(l); ok {
			pm[k] = v
		} else {
			pm[l] = "\x00comment"
		}
	}
	cm := map[string]string{}
	for _, l := range cur {
		if k, v, ok := split(l); ok {
			cm[k] = v
			if old, had := pm[k]; !had {
				added = append(added, l)
			} else if old != v {
				changed = append(changed, k+": "+old+" -> "+v)
			}
		} else {
			cm[l] = "\x00comment"
			if _, had := pm[l]; !had {
				added = append(added, l)
			}
		}
	}
	for _, l := range prev {
		k, _, ok := split(l)
		if !ok {
			k = l
		}
		if _, still := cm[k]; !still {
			removed = append(removed, l)
		}
	}
	return
}

// captureCfgDiff walks a full-reply capture in time order and, for every
// setparam that carries system_cfg, prints what changed since the previous one
// for the same device. The lines are already sanitized (keys verbatim,
// credentials and identifiers redacted). This is the exact evidence the
// controller-intent mapping needs (docs/14, docs/15).
func captureCfgDiff(dir string, out io.Writer) error {
	files, _ := filepath.Glob(filepath.Join(dir, "capture-*.jsonl"))
	if len(files) == 0 {
		return fmt.Errorf("no capture-*.jsonl files in %s", dir)
	}
	sort.Strings(files)
	last := map[string][]string{}
	n := 0
	const maxLines = 200
	for _, fn := range files {
		fh, err := os.Open(fn)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var l struct {
				T      int64  `json:"t_ms"`
				Device string `json:"device"`
				Dir    string `json:"dir"`
				Body   struct {
					Type       string   `json:"_type"`
					Cfgversion string   `json:"cfgversion"`
					SystemCfg  []string `json:"system_cfg"`
				} `json:"body"`
			}
			if json.Unmarshal(sc.Bytes(), &l) != nil || l.Dir != "controller->device" || l.Body.Type != "setparam" || l.Body.SystemCfg == nil {
				continue
			}
			n++
			prev, had := last[l.Device]
			last[l.Device] = l.Body.SystemCfg
			if !had {
				fmt.Fprintf(out, "[%s] +%dms %s setparam cfgversion=%s: first system_cfg seen (%d lines), no earlier one to compare\n", filepath.Base(fn), l.T, l.Device, l.Body.Cfgversion, len(l.Body.SystemCfg))
				continue
			}
			add, rem, chg := cfgDiff(prev, l.Body.SystemCfg)
			fmt.Fprintf(out, "[%s] +%dms %s setparam cfgversion=%s: %d -> %d lines, %d added, %d removed, %d changed\n", filepath.Base(fn), l.T, l.Device, l.Body.Cfgversion, len(prev), len(l.Body.SystemCfg), len(add), len(rem), len(chg))
			show := func(prefix string, ls []string) {
				for i, x := range ls {
					if i == maxLines {
						fmt.Fprintf(out, "    %s... %d more\n", prefix, len(ls)-maxLines)
						break
					}
					fmt.Fprintf(out, "    %s %s\n", prefix, x)
				}
			}
			show("+", add)
			show("-", rem)
			show("~", chg)
		}
		fh.Close()
	}
	fmt.Fprintf(out, "%d setparam message(s) carried system_cfg\n", n)
	return nil
}
