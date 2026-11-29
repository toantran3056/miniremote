package main

import (
	"fmt"
	"os"

	"miniremote/host/internal/encode"
)

const appVersion = "0.0.1-dev"

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "version":
		fmt.Printf("mrhost %s\n", appVersion)
		if dll, err := encode.FindOpenH264DLL(); err == nil {
			if ver, err := encode.QueryOpenH264Version(dll); err == nil {
				fmt.Printf("openh264 %s (%s)\n", ver.String(), ver.DLLPath)
			} else {
				fmt.Printf("openh264 error: %v\n", err)
			}
		} else {
			fmt.Printf("openh264: %v\n", err)
		}
	case "diag":
		fmt.Printf("mrhost %s diagnostics (Phase 0 stub)\n", appVersion)
		dll, err := encode.FindOpenH264DLL()
		if err != nil {
			fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
			os.Exit(1)
		}
		ver, err := encode.QueryOpenH264Version(dll)
		if err != nil {
			fmt.Fprintf(os.Stderr, "openh264: FAIL (%v)\n", err)
			os.Exit(1)
		}
		fmt.Printf("openh264: OK (version %s, path %s)\n", ver.String(), ver.DLLPath)
	case "service", "agent", "tray", "install", "uninstall", "pair", "run-console":
		fmt.Printf("subcommand %q is not yet implemented (Phase 0 scaffold)\n", os.Args[1])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Println("Usage: mrhost <service|agent|tray|install|uninstall|pair|run-console|diag|version>")
}
