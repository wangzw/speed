//go:build linux

// Command faketool is a command-line tool that keeps its own login in a configuration directory and
// refreshes it when used, for the credential journeys' directory kind faketool.
//
// Usage: faketool [-config dir] login [-deadline RFC3339] | use | refresh | logout. The directory
// defaults to $FAKETOOL_CONFIG. Exit codes: 0 success, 1 failure, 2 usage, 3 not logged in, 4 the
// login is past its deadline, 5 the lock stayed held.
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	loginFile = "login.json"
	lockFile  = "login.lock"
)

const (
	exitFailed     = 1
	exitUsage      = 2
	exitLoggedOut  = 3
	exitPastLogin  = 4
	exitLockHeld   = 5
	defaultTTL     = time.Hour
	defaultLockFor = 30 * time.Second
)

// login is the content of login.json.
type login struct {
	Account      string     `json:"account"`
	AccessToken  string     `json:"access_token,omitempty"`
	ExpiresAt    time.Time  `json:"expires_at"`
	RefreshToken string     `json:"refresh_token,omitempty"`
	Deadline     *time.Time `json:"deadline,omitempty"`
	LoggedOut    bool       `json:"logged_out,omitempty"`
	Refreshes    int        `json:"refreshes"`
}

// exitError ends the program with code after printing its message to standard error.
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }

func fail(code int, format string, args ...any) error {
	return &exitError{code: code, msg: fmt.Sprintf(format, args...)}
}

func main() {
	err := run(os.Args[1:])
	var exit *exitError
	switch {
	case err == nil:
		return
	case errors.As(err, &exit):
		fmt.Fprintln(os.Stderr, "faketool:", exit.msg)
		os.Exit(exit.code)
	default:
		fmt.Fprintln(os.Stderr, "faketool:", err)
		os.Exit(exitFailed)
	}
}

func run(args []string) error {
	global := flag.NewFlagSet("faketool", flag.ContinueOnError)
	dir := global.String("config", os.Getenv("FAKETOOL_CONFIG"), "the configuration directory")
	if err := global.Parse(args); err != nil {
		return fail(exitUsage, "%v", err)
	}
	if *dir == "" || global.NArg() == 0 {
		return fail(exitUsage, "usage: faketool [-config dir] login|use|refresh|logout")
	}
	ttl, err := durationEnv("FAKETOOL_TOKEN_TTL", defaultTTL)
	if err != nil {
		return err
	}
	cmd, rest := global.Arg(0), global.Args()[1:]
	if cmd == "login" {
		return doLogin(*dir, ttl, rest)
	}
	unlock, err := lock(*dir)
	if err != nil {
		return err
	}
	defer unlock()
	switch cmd {
	case "use":
		return doUse(*dir, ttl)
	case "refresh":
		l, readErr := usable(*dir)
		if readErr != nil {
			return readErr
		}
		return refresh(*dir, ttl, l)
	case "logout":
		if err = save(*dir, login{LoggedOut: true}); err == nil {
			fmt.Println("logged out")
		}
		return err
	default:
		return fail(exitUsage, "unknown command %q", cmd)
	}
}

// doLogin asks for the account on the terminal and writes a new login under the lock.
func doLogin(dir string, ttl time.Duration, args []string) error {
	flags := flag.NewFlagSet("login", flag.ContinueOnError)
	deadline := flags.String("deadline", "", "a fixed end of the login, RFC 3339")
	if err := flags.Parse(args); err != nil {
		return fail(exitUsage, "%v", err)
	}
	if info, err := os.Stdin.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return fail(exitUsage, "login needs a terminal")
	}
	fmt.Print("Account: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	account := strings.TrimSpace(line)
	if account == "" {
		return fail(exitFailed, "no account was entered: %v", err)
	}
	l := login{Account: account, RefreshToken: "rt-" + rand.Text()}
	if *deadline != "" {
		at, parseErr := time.Parse(time.RFC3339, *deadline)
		if parseErr != nil {
			return fail(exitUsage, "the deadline: %v", parseErr)
		}
		l.Deadline = &at
	}
	issue(&l, ttl)
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err = save(dir, l); err != nil {
		return err
	}
	fmt.Println("logged in as", account)
	return nil
}

// doUse succeeds while the login is usable, refreshing an expired token first.
func doUse(dir string, ttl time.Duration) error {
	l, err := usable(dir)
	if err != nil {
		return err
	}
	if !time.Now().Before(l.ExpiresAt) {
		if err = refresh(dir, ttl, l); err != nil {
			return err
		}
	}
	fmt.Println("ok", l.Account)
	return nil
}

func refresh(dir string, ttl time.Duration, l login) error {
	issue(&l, ttl)
	l.Refreshes++
	if err := save(dir, l); err != nil {
		return err
	}
	fmt.Println("refreshed")
	return nil
}

func issue(l *login, ttl time.Duration) {
	l.AccessToken = "at-" + rand.Text()
	l.ExpiresAt = time.Now().Add(ttl).UTC()
}

// usable reads the login and fails unless it is logged in and before its deadline.
func usable(dir string) (login, error) {
	var l login
	data, err := os.ReadFile(filepath.Join(dir, loginFile)) //nolint:gosec // G304: the directory is the tool's own configuration directory.
	if errors.Is(err, fs.ErrNotExist) {
		return l, fail(exitLoggedOut, "not logged in")
	}
	if err != nil {
		return l, err
	}
	if json.Unmarshal(data, &l) != nil || l.LoggedOut || l.RefreshToken == "" {
		return l, fail(exitLoggedOut, "not logged in")
	}
	if l.Deadline != nil && !time.Now().Before(*l.Deadline) {
		return l, fail(exitPastLogin, "the login has expired")
	}
	return l, nil
}

// save writes the login to a temporary file and renames it into place.
func save(dir string, l login) error {
	data, err := json.Marshal(l) //nolint:gosec // G117: the login file is where the tool keeps its tokens.
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".login-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), filepath.Join(dir, loginFile)) //nolint:gosec // G703: both paths are in the tool's own configuration directory.
	}
	if err != nil {
		_ = os.Remove(f.Name()) //nolint:gosec // G703: the temporary file was created in the tool's own configuration directory.
	}
	return err
}

// lock takes the flock(2) lock on login.lock, trying for $FAKETOOL_LOCK_WAIT.
func lock(dir string) (func(), error) {
	wait, err := durationEnv("FAKETOOL_LOCK_WAIT", defaultLockFor)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the directory is the tool's own configuration directory.
	if err != nil {
		return nil, err
	}
	give := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // G115: a descriptor fits in an int.
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(give) {
			_ = f.Close()
			return nil, fail(exitLockHeld, "the lock stayed held: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func durationEnv(name string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fail(exitUsage, "%s=%q is not a positive duration", name, raw)
	}
	return d, nil
}
