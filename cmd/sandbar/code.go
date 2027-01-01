package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/lullabot/sandbar/internal/landgh"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"
	"github.com/lullabot/sandbar/internal/webeditor"
)

// runCode implements the `sandbar code <name>` subcommand, the foreground
// counterpart of the board's `c`. This half turns arguments into a provider,
// as runPasteImage does; doCode does the rest.
func runCode(args []string) error {
	fs := flag.NewFlagSet("code", flag.ContinueOnError)
	profileFlag := fs.String("profile", "", "Connection profile NAME lives on (only needed when NAME exists under more than one enabled profile)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), `Usage: sandbar code NAME [--profile <name>]

Open VS Code in this machine's browser, editing files inside NAME.

The command keeps running for as long as the editor is open. Press Ctrl-C to
stop the editor in the VM, and a second time to exit without waiting for it to
stop. The address it prints contains a key to the editor and its terminal, so
do not share it.

The first run asks you to accept Microsoft's license terms. The first run for
each VM also downloads VS Code into it, which can take several minutes.

The named VM must already exist and be running (see 'sandbar' to list instances,
or 'sandbar create' to make one). If NAME is managed under more than one
connection profile, --profile picks which one to target.
`)
	}
	if err := fs.Parse(reorderShellFlags(args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // usage was already printed; -h/--help is not a failure
		}
		return err // flag package already printed usage
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("sandbar code: need exactly one VM name")
	}
	name := fs.Arg(0)

	store := loadStore()
	reg, loadErr := registry.Load()
	if reg == nil {
		reg = registry.NewEmpty()
	}
	if loadErr != nil {
		fmt.Fprintln(os.Stderr, "warning:", loadErr)
	}

	// Not resolveShellProvider: the session needs the profile's scope as well,
	// to give equal VM names in two profiles different browser addresses.
	target, err := resolveVMProfile(store, reg, name, *profileFlag)
	if err != nil {
		return fmt.Errorf("sandbar code: %w", err)
	}
	p, scope, err := providerForProfile(target)
	if err != nil {
		return fmt.Errorf("sandbar code: %w", err)
	}
	if err := p.Preflight(); err != nil {
		return err
	}
	return doCode(p, scope, name, os.Stdin, isTerminal(os.Stdin), os.Stdout, landgh.New().OpenInBrowser)
}

// doCode checks that the VM is running, then the license, and only then
// touches the guest. It returns when the session is over.
func doCode(p provider.Provider, scope registry.Scope, name string, stdin io.Reader, tty bool, stdout io.Writer, open func(context.Context, string) error) error {
	target, err := codeTarget(p, name)
	if err != nil {
		return err
	}
	accepted, err := acceptCodeLicense(stdout, stdin, tty)
	if err != nil {
		return err
	}
	if !accepted {
		// As with `sandbar publish`, a no is an answer and not a failure.
		fmt.Fprintln(stdout, "sandbar code: declined; nothing was installed")
		return nil
	}

	// Installed only now, because a ctrl-C at the license prompt should end
	// the program, and a blocked read would not notice a cancelled context.
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	// Under nohup SIGHUP is ignored, and asking for it would undo that.
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	// Stopping can take several seconds. Giving the signals their default
	// effect back lets a second ctrl-C end sandbar at once; the guest still
	// stops the server, because its stdin closes with this process.
	context.AfterFunc(ctx, stop)

	session := &webeditor.Session{
		Provider: p,
		VM:       target,
		Scope:    scope,
		Open:     open,
		OnReady:  func(string) { fmt.Fprintln(stdout, "press Ctrl-C to stop it") },
	}
	if err := session.Run(ctx, stdout); err != nil {
		return fmt.Errorf("sandbar code: %w", err)
	}
	return nil
}

// codeTarget looks up name and refuses an unknown or stopped VM in the words
// `sandbar shell` uses.
func codeTarget(l vmLookup, name string) (vm.VM, error) {
	found, err := l.Get(name)
	if err != nil {
		if errors.Is(err, vm.ErrNotFound) {
			return vm.VM{}, fmt.Errorf("sandbar code: no VM named %q (run 'sandbar' to list instances)", name)
		}
		return vm.VM{}, fmt.Errorf("sandbar code: %w", err)
	}
	if found.Status != limaRunning {
		return vm.VM{}, fmt.Errorf("sandbar code: VM %q is not running (status: %s); start it first", name, found.Status)
	}
	return found, nil
}

// acceptCodeLicense reports whether the user accepts Microsoft's terms, asking
// only if this workstation has no stored yes. The question is the user's to
// answer, so there is no flag for it and piped input never counts.
func acceptCodeLicense(stdout io.Writer, stdin io.Reader, tty bool) (bool, error) {
	accepted, err := webeditor.LicenseAccepted()
	if err != nil {
		// Asking again repairs a damaged record, since a yes replaces it.
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	if accepted {
		return true, nil
	}

	unanswered := errors.New("sandbar code: VS Code needs you to accept Microsoft's license terms, and there is no terminal to ask on; " +
		"run this command once in a terminal to answer")
	if !tty {
		return false, unanswered
	}
	fmt.Fprintf(stdout, `sandbar will install VS Code from Microsoft in the VM. Using it means accepting Microsoft's terms:
  License terms:     %s
  Privacy statement: %s
Do you accept them? [y/N] `, webeditor.LicenseURL, webeditor.PrivacyURL)
	line, readErr := bufio.NewReader(stdin).ReadString('\n')
	if readErr != nil && line == "" {
		// isTerminal accepts any character device, /dev/null included.
		fmt.Fprintln(stdout)
		return false, unanswered
	}
	if line = strings.ToLower(strings.TrimSpace(line)); line != "y" && line != "yes" {
		return false, nil
	}
	if err := webeditor.SaveLicenseAccepted(); err != nil {
		// The answer still holds for this run; it will be asked again.
		fmt.Fprintln(os.Stderr, "warning:", err)
	}
	return true, nil
}
