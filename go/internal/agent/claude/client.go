// Package claude is the coding-agent client for Symphony's Claude execution
// layer. It speaks the Claude Code CLI stream-json protocol over stdio: a single
// persistent `claude` subprocess is launched in the per-issue workspace, the
// first turn carries the rendered prompt, and continuation turns reuse the same
// live process/thread (SPEC section 10, retargeted from Codex app-server to
// Claude Code).
package claude

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Normalized error categories (SPEC section 10.6, retargeted).
var (
	ErrClaudeNotFound      = errors.New("claude_not_found")
	ErrInvalidWorkspaceCWD = errors.New("invalid_workspace_cwd")
	ErrStartupFailed       = errors.New("startup_failed")
	ErrResponseTimeout     = errors.New("response_timeout")
	ErrTurnTimeout         = errors.New("turn_timeout")
	ErrPortExit            = errors.New("port_exit")
	ErrTurnFailed          = errors.New("turn_failed")
)

// maxLine bounds a single stdout line for safe buffering (SPEC section 10.1).
const maxLine = 10 * 1024 * 1024

// stopGrace is how long Stop waits for a clean exit after closing stdin before
// killing the process group.
const stopGrace = 5 * time.Second

// Options configures a Claude client session.
type Options struct {
	// Command is the full shell command (default from config.Claude.Command),
	// launched via `bash -lc` in the workspace directory.
	Command string
	// WorkspacePath is the absolute per-issue workspace; it becomes the agent cwd.
	WorkspacePath string
	ReadTimeout   time.Duration // startup/init read timeout
	TurnTimeout   time.Duration // per-turn total timeout
	Logger        *slog.Logger
	// OnEvent receives structured runtime events; may be nil.
	OnEvent func(Event)
}

// Client drives one Claude Code session.
type Client struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	events     chan event
	stderrDone chan struct{}
	logger     *slog.Logger
	opts       Options

	// mu guards threadID/turnID, which are written by the turn-processing
	// goroutine and read by drainStderr.
	mu       sync.Mutex
	threadID string
	turnID   string

	stopOnce sync.Once
	stopErr  error
}

func (c *Client) setThread(id string) {
	c.mu.Lock()
	c.threadID = id
	c.mu.Unlock()
}

func (c *Client) setTurn(id string) {
	c.mu.Lock()
	c.turnID = id
	c.mu.Unlock()
}

func (c *Client) ids() (thread, turn string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.threadID, c.turnID
}

// Start launches the subprocess in the workspace, begins reading stdout, and
// waits for the init event that establishes the thread id.
func Start(opts Options) (*Client, error) {
	if opts.WorkspacePath == "" || !filepath.IsAbs(opts.WorkspacePath) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidWorkspaceCWD, opts.WorkspacePath)
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	cmd := exec.Command("bash", "-lc", opts.Command)
	cmd.Dir = opts.WorkspacePath
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: stdin: %v", ErrStartupFailed, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: stdout: %v", ErrStartupFailed, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: stderr: %v", ErrStartupFailed, err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrClaudeNotFound, err)
	}

	c := &Client{
		cmd:        cmd,
		stdin:      stdin,
		events:     make(chan event, 256),
		stderrDone: make(chan struct{}),
		logger:     opts.Logger,
		opts:       opts,
	}
	go c.readLoop(stdout)
	go c.drainStderr(stderr)

	if err := c.awaitInit(); err != nil {
		_ = c.Stop()
		return nil, err
	}
	return c, nil
}

// ThreadID returns the Claude session id used as the thread identity.
func (c *Client) ThreadID() string {
	thread, _ := c.ids()
	return thread
}

// awaitInit consumes events until the system/init event, with a read timeout.
func (c *Client) awaitInit() error {
	timer := time.NewTimer(c.opts.ReadTimeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-c.events:
			if !ok {
				return fmt.Errorf("%w: process exited before init", ErrStartupFailed)
			}
			if ev.typ == "system" && ev.subtype == "init" {
				c.setThread(ev.sessionID)
				c.emit(Event{Kind: KindSessionStarted, ThreadID: ev.sessionID})
				return nil
			}
			// Tolerate any pre-init chatter (rate-limit events, etc.).
		case <-timer.C:
			return fmt.Errorf("%w: no init within %s", ErrResponseTimeout, c.opts.ReadTimeout)
		}
	}
}

// RunTurn sends the prompt as a user message and processes events until the
// turn's result. A successful result returns nil; an error result, timeout, or
// process exit returns the corresponding error category.
func (c *Client) RunTurn(prompt string) error {
	if err := c.send(prompt); err != nil {
		return err
	}
	timer := time.NewTimer(c.opts.TurnTimeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-c.events:
			if !ok {
				return fmt.Errorf("%w: process exited mid-turn", ErrPortExit)
			}
			c.handle(ev)
			if ev.typ == "result" {
				if ev.isError || (ev.subtype != "" && ev.subtype != "success") {
					return fmt.Errorf("%w: result subtype=%q is_error=%v", ErrTurnFailed, ev.subtype, ev.isError)
				}
				return nil
			}
		case <-timer.C:
			return fmt.Errorf("%w after %s", ErrTurnTimeout, c.opts.TurnTimeout)
		}
	}
}

// send writes one stream-json user message line to stdin.
func (c *Client) send(prompt string) error {
	line, err := encodeUserMessage(prompt)
	if err != nil {
		return err
	}
	if _, err := c.stdin.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("%w: write stdin: %v", ErrPortExit, err)
	}
	return nil
}

// handle updates turn state and forwards a structured event for one raw event.
func (c *Client) handle(ev event) {
	if ev.turnID != "" {
		c.setTurn(ev.turnID)
	}
	switch ev.typ {
	case "result":
		kind := KindTurnCompleted
		if ev.isError || (ev.subtype != "" && ev.subtype != "success") {
			kind = KindTurnFailed
		}
		c.emit(Event{Kind: kind, Message: ev.text, Usage: toUsage(ev.usage)})
	case "assistant":
		// Deliberately no Usage here: assistant events carry in-progress token
		// counts that overlap the turn's final result usage. Attaching it would
		// let the orchestrator double-count, so token totals accumulate only from
		// turn_completed events (SPEC section 13.5).
		c.emit(Event{Kind: KindNotification, Message: ev.text})
	case "rate_limit_event":
		c.emit(Event{Kind: KindRateLimit, RateLimit: ev.rateLimit})
	case "malformed":
		c.emit(Event{Kind: KindMalformed})
	default:
		c.emit(Event{Kind: KindOther, Message: ev.text})
	}
}

// emit builds the session id and dispatches to the callback.
func (c *Client) emit(e Event) {
	e.Timestamp = time.Now().UTC()
	thread, turn := c.ids()
	if e.ThreadID == "" {
		e.ThreadID = thread
	}
	if e.TurnID == "" {
		e.TurnID = turn
	}
	if e.ThreadID != "" && e.TurnID != "" {
		e.SessionID = e.ThreadID + "-" + e.TurnID
	}
	if c.opts.OnEvent != nil {
		c.opts.OnEvent(e)
	}
}

func toUsage(u *usage) *Usage {
	if u == nil {
		return nil
	}
	return &Usage{Input: u.input(), Output: u.OutputTokens, Total: u.total()}
}

// readLoop scans stdout lines, parses each into an event, and forwards them.
// It closes the events channel on EOF/read error so consumers observe exit.
func (c *Client) readLoop(stdout io.Reader) {
	defer close(c.events)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		c.events <- parseEvent(line)
	}
}

// drainStderr keeps diagnostic stderr separate from the protocol stream
// (SPEC section 10.3), logging it at debug level.
func (c *Client) drainStderr(stderr io.Reader) {
	defer close(c.stderrDone)
	sc := bufio.NewScanner(stderr)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	for sc.Scan() {
		thread, _ := c.ids()
		c.logger.Debug("claude stderr", "session_id", thread, "line", sc.Text())
	}
}

// Stop closes stdin to end the session, then shuts down cleanly while honoring
// os/exec's contract that all pipe reads must complete before Wait is called.
// It drains the events channel until readLoop reaches stdout EOF (the signal
// that reading is done); if the process does not exit within stopGrace it is
// force-killed to unblock those reads. Only then is cmd.Wait called.
func (c *Client) Stop() error {
	c.stopOnce.Do(func() { c.stopErr = c.stop() })
	return c.stopErr
}

func (c *Client) stop() error {
	_ = c.stdin.Close()

	drained := make(chan struct{})
	go func() {
		for range c.events { // returns when readLoop closes the channel at EOF
		}
		// Both stdout (events) and stderr reads must complete before Wait.
		<-c.stderrDone
		close(drained)
	}()

	select {
	case <-drained:
	case <-time.After(stopGrace):
		c.killGroup() // force EOF on the pipes so readLoop/drainStderr finish
		<-drained
	}

	return c.cmd.Wait()
}

func (c *Client) killGroup() {
	if c.cmd.Process != nil {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
	}
}
