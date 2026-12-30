package main

// XDPanel: a small panel for Xray's XDRIVE transport (VLESS over Google
// Drive). One binary: "xdpanel serve" is the web panel (systemd unit
// xdpanel), "xdpanel" alone opens the SSH menu.

import (
	"fmt"
	"os"

	"golang.org/x/term"
)

var version = "dev"

const repo = "sahand363/xdpanel"

func main() {
	dir := os.Getenv("XDPANEL_DIR")
	if dir == "" {
		dir = "/etc/xdpanel"
	}
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	arg := func(i int) string {
		if len(os.Args) > i {
			return os.Args[i]
		}
		return ""
	}
	switch cmd {
	case "serve":
		serve(dir)
	case "init":
		initDefaults(dir, true)
	case "", "menu":
		if cmd == "" && !term.IsTerminal(int(os.Stdin.Fd())) {
			serve(dir)
			return
		}
		runMenu(dir)
	case "install-xray":
		if err := installXray(dir, arg(2), func(f string, a ...any) { fmt.Printf(f+"\n", a...) }); err != nil {
			fmt.Println("Xray install failed:", err)
			os.Exit(1)
		}
	case "apply":
		s, err := OpenStore(dir)
		if err == nil {
			err = applyXray(s)
		}
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
	case "update":
		if err := selfUpdate(); err != nil {
			fmt.Println("Update failed:", err)
			os.Exit(1)
		}
	case "backup":
		if err := cliBackup(dir, arg(2)); err != nil {
			fmt.Println("Backup failed:", err)
			os.Exit(1)
		}
	case "restore":
		if arg(2) == "" {
			fmt.Println("usage: xdpanel restore FILE")
			os.Exit(2)
		}
		if err := cliRestore(dir, arg(2)); err != nil {
			fmt.Println("Restore failed:", err)
			os.Exit(1)
		}
	case "uninstall":
		uninstall(dir)
	case "version", "-v", "--version":
		fmt.Println("XDPanel", version)
	default:
		fmt.Println("usage: xdpanel [menu|serve|install-xray [VERSION]|apply|update|backup [FILE]|restore FILE|uninstall|version]")
	}
}
