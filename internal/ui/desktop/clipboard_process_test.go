package desktop

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/clipguard"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/core"
)

// Use a second process with the same test cache, never the system clipboard.
func TestClipboardPeerProcess(t *testing.T) {
	cache := os.Getenv("FERRY_TEST_CLIPBOARD_CACHE")
	if cache == "" {
		t.Skip("child process only")
	}
	g, err := clipguard.Open(cache, true)
	if err != nil {
		t.Fatal(err)
	}
	commands := bufio.NewScanner(os.Stdin)
	for {
		peers, err := g.Peers()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Println(peers.Open, peers.Visible)
		if !commands.Scan() {
			return // Exit without Close to exercise OS lock cleanup.
		}
		if err := g.SetVisible(commands.Text() == "show"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestClipboardAcrossProcesses(t *testing.T) {
	ln := directListener(t)
	req, err := launch.Parse([]string{ln.Addr().String()}, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	var cache string
	a := hiddenTestApp(t, func(cx *core.Scope) core.Node {
		cache = cx.CacheDir()
		return Direct(cx, req)
	})
	p := testpeer.Accept(t, ln, 6)
	w := a.Surface("title:" + req.Profile.DisplayName())
	w.WaitFor("id:more-menu", 3*time.Second)
	press := func(action string) {
		w.Press("id:more-menu")
		w.Press("id:" + action)
	}
	press("auto-clipboard")
	a.Advance(time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClipboardPeerProcess$")
	cmd.Env = append(os.Environ(), "FERRY_TEST_CLIPBOARD_CACHE="+cache)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			in.Close()
			cmd.Wait()
		}
	}()
	replies := bufio.NewScanner(out)
	peer := func(command, want string) {
		t.Helper()
		if command != "" {
			fmt.Fprintln(in, command)
		}
		if !replies.Scan() || replies.Text() != want {
			t.Fatalf("peer observed %q after %q, want %q", replies.Text(), command, want)
		}
	}
	peer("", "true true")
	clipboardText(p, "blocked")
	a.Advance(time.Second)
	if a.Clipboard != "" {
		t.Fatal("a second process did not stop inbound synchronization")
	}
	press("auto-clipboard")
	w.WaitFor("text:"+clipboardWindowHint, time.Second)
	a.Clipboard = "manual"
	press("send-text")
	p.Want(append([]byte{6, 0, 0, 0, 0, 0, 0, 6}, "manual"...))
	a.SetWindowEnvironment(req.Profile.DisplayName(), func(env *core.Environment) { env.Minimized = true })
	peer("show", "true false")
	a.SetWindowEnvironment(req.Profile.DisplayName(), func(env *core.Environment) { env.Minimized = false })
	peer("hide", "true true")
	a.Advance(time.Second)
	press("auto-clipboard")
	clipboardText(p, "allowed")
	a.Advance(time.Second)
	if a.Clipboard != "allowed" {
		t.Fatal("minimized peer prevented explicit opt-in")
	}
	// A much shorter appearance than the poll interval must still revoke
	// the old session's opt-in, even if the other process exits first.
	peer("show", "true true")
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	a.Clipboard = "private"
	a.ClipboardChangeCount++
	a.Advance(time.Second)
	desktopFrame(p) // No outbound clipboard packet.
	press("auto-clipboard")
	clipboardText(p, "again")
	a.Advance(time.Second)
	if a.Clipboard != "again" {
		t.Fatal("exited peer still blocked explicit synchronization")
	}
}

func TestClipboardPeerCancelsDelayedReceive(t *testing.T) {
	ln := directListener(t)
	req, err := launch.Parse([]string{ln.Addr().String()}, os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	var cache string
	a := hiddenTestApp(t, func(cx *core.Scope) core.Node {
		cache = cx.CacheDir()
		return Direct(cx, req)
	})
	p := testpeer.Accept(t, ln, 6)
	w := a.Surface("title:" + req.Profile.DisplayName())
	w.WaitFor("id:more-menu", 3*time.Second)
	w.Press("id:more-menu")
	w.Press("id:receive-text")
	w.WaitFor("id:cancel-receive", time.Second)
	g, err := clipguard.Open(cache, true)
	if err != nil {
		t.Fatal(err)
	}
	g.Close()
	clipboardText(p, "late")
	// A delayed receive can finish before the 500 ms peer monitor ticks.
	a.Advance(300 * time.Millisecond)
	if a.Clipboard != "" || w.Exists("id:cancel-receive") {
		t.Fatal("a delayed receive survived a brief external session")
	}
}
