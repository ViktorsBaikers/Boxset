package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// calendarToken writes a fresh 64-lowerhex feed token into an operator-chosen
// exclusive 0600 regular file, fsyncing file and parent. It prints neither
// the token nor any URL, grants no authority and makes no network call.
func calendarToken(args []string, stdout, stderr io.Writer) int {
	var output string
	for i, arg := range args {
		switch {
		case arg == "--output" && output == "" && i+1 < len(args):
			output = args[i+1]
		case output != "" && i > 0 && args[i-1] == "--output":
		default:
			say(stderr, "usage: boxset calendar-token --output <operator_chosen_file>\n")
			return exitUsage
		}
	}
	if output == "" || !filepath.IsAbs(output) {
		say(stderr, "boxset: calendar-token needs an absolute --output path\n")
		return exitUsage
	}
	dir := filepath.Dir(output)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return refuse(stderr, "token_output_invalid", errors.New("output directory must be a real directory"))
	}
	if st, err := os.Lstat(output); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return refuse(stderr, "token_output_invalid", errors.New("output must not be a symlink or special file"))
		}
		return refuse(stderr, "token_output_exists", errors.New("output file already exists; choose a fresh path"))
	} else if !errors.Is(err, os.ErrNotExist) {
		return refuse(stderr, "token_output_invalid", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return refuse(stderr, "token_random_failed", err)
	}
	token := hex.EncodeToString(raw)
	f, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return refuse(stderr, "token_output_invalid", err)
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(output)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		cleanup()
		return refuse(stderr, "token_output_invalid", errors.New("created file is not a private regular file"))
	}
	if _, err := io.WriteString(f, token+"\n"); err != nil {
		cleanup()
		return refuse(stderr, "token_write_failed", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return refuse(stderr, "token_sync_failed", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(output)
		return refuse(stderr, "token_write_failed", err)
	}
	df, err := os.Open(dir)
	if err != nil {
		return refuse(stderr, "token_sync_failed", err)
	}
	syncErr := df.Sync()
	_ = df.Close()
	if syncErr != nil {
		return refuse(stderr, "token_sync_failed", syncErr)
	}
	say(stdout, "boxset: calendar token written (%s)\n", filepath.Base(output))
	return 0
}
