package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

// version is set by install.sh; plain Go builds remain development builds.
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rex-kit-hook version | serve | install | uninstall [--home PATH]")
	}
	if args[0] == "complete" {
		if len(args) != 2 || !validSessionID(args[1]) {
			return fmt.Errorf("usage: rex-kit-hook complete SESSION_ID (nonempty letters, digits, hyphens or underscores)")
		}
		if err := completeNaming(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "rex-kit-hook: unable to save naming completion:", err)
		}
		return nil
	}
	if args[0] == "version" {
		if len(args) != 1 {
			return fmt.Errorf("version takes no arguments")
		}
		fmt.Println("rex-kit-hook " + version)
		return nil
	}
	if args[0] == "serve" {
		if len(args) != 1 {
			return fmt.Errorf("serve takes no arguments")
		}
		target := os.Getenv("REX_BLOCK")
		if target == "" {
			// Older Rex releases expose REX_SESSION instead of REX_BLOCK.
			target = os.Getenv("REX_SESSION")
		}
		return serve(os.Stdin, os.Stdout, target)
	}
	if args[0] != "install" && args[0] != "uninstall" {
		return fmt.Errorf("unknown command %q", args[0])
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	home := flags.String("home", "", "Override home for isolated installation")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *home == "" {
		var err error
		*home, err = os.UserHomeDir()
		if err != nil {
			return err
		}
	}
	abs, err := filepath.Abs(*home)
	if err != nil {
		return err
	}
	message, err := update(abs, args[0] == "uninstall")
	if err != nil {
		return err
	}
	fmt.Println(message)
	if args[0] == "install" {
		fmt.Println("Start a new Kit session from Rex to activate the hook.")
	}
	return nil
}
