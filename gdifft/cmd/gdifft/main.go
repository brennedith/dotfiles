// gdifft serves difftastic's terminal output for git changes over a local
// HTTP server. The program starts a server and opens a browser; every
// request re-renders the diff server-side. See internal/web for the page
// and internal/git for the plumbing behind it.
//
// Each run listens on a free port picked by the OS, so any number of
// instances run side by side; -ip and -port bind a chosen address instead,
// and a taken or malformed one is an error, never a silent fallback.
//
// usage:
//
//	gdifft                  # serve the repo in the current directory
//	gdifft [-dir DIR] [-commits N] [-ip IP] [-port PORT] [REV [REV2]]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"

	"gdifft/internal/git"
	"gdifft/internal/review"
	"gdifft/internal/web"
)

const usage = "gdifft [-dir DIR] [-commits N] [-ip IP] [-port PORT] [REV [REV2]]"

// errHelp marks a requested help screen.
var errHelp = errors.New("help requested")

// Options is the parsed command line.
type Options struct {
	Dir        string
	MaxCommits int
	IP         string
	Port       int
	Positional []string
}

// parseFlags splits the CLI args into the -dir flag, the -commits cap (-1 =
// all commits), the -ip and -port listen address and the positional REV
// [REV2] args.
func parseFlags(args []string) (Options, error) {
	fs := flag.NewFlagSet("gdifft", flag.ContinueOnError)
	// flag's own error output would duplicate what main prints
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	dir := fs.String("dir", ".", "")
	commits := fs.String("commits", "500", "")
	ip := fs.String("ip", "127.0.0.1", "")
	port := fs.Int("port", 0, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return Options{}, errHelp
		}
		return Options{}, err
	}
	maxCommits, err := parseCommits(*commits)
	if err != nil {
		return Options{}, err
	}
	positional := fs.Args()
	if len(positional) > 2 {
		return Options{}, errors.New("too many arguments")
	}
	return Options{Dir: *dir, MaxCommits: maxCommits, IP: *ip, Port: *port, Positional: positional}, nil
}

// parseCommits validates a -commits value: -1 means total history, anything
// else is a non-negative count.
func parseCommits(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("invalid -commits value %q", s)
	}
	if n < -1 {
		return 0, fmt.Errorf("invalid -commits value %q (use -1 for total history)", s)
	}
	return n, nil
}

func main() {
	opts, err := parseFlags(os.Args[1:])
	if err != nil {
		if errors.Is(err, errHelp) {
			fmt.Println("usage: " + usage)
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "usage: "+usage)
		os.Exit(1)
	}
	if err := os.Chdir(opts.Dir); err != nil {
		fmt.Fprintf(os.Stderr, "no such directory: %s\n", opts.Dir)
		os.Exit(1)
	}
	repo, err := git.Open()
	if err != nil {
		fmt.Fprintln(os.Stderr, "not inside a git repository")
		os.Exit(1)
	}
	for _, s := range opts.Positional {
		if err := git.ValidatePositional(s); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	rev, rev2 := "HEAD", "worktree"
	if len(opts.Positional) > 0 {
		rev = repo.ResolveRef(opts.Positional[0])
	}
	if len(opts.Positional) > 1 {
		rev2 = repo.ResolveRef(opts.Positional[1])
	}
	if err := repo.LoadCommits(opts.MaxCommits); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	gitDir, err := git.GitDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	app := web.New(repo, review.Open(gitDir), rev, rev2, opts.MaxCommits)

	ln, err := net.Listen("tcp", net.JoinHostPort(opts.IP, strconv.Itoa(opts.Port)))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	url := "http://" + ln.Addr().String() + "/"
	fmt.Printf("difftastic serving %s in %s (Ctrl-C to stop)\n", url, repo.Dir)

	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	exec.Command(opener, url).Run()
	http.Serve(ln, app)
}
