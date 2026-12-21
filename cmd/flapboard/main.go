package main

import (
	"os"

	"github.com/mschulkind-oss/flapboard/internal/buildinfo"
	"github.com/mschulkind-oss/flapboard/internal/cli"
)

var version = ""

func main() {
	info := buildinfo.Current()
	if version != "" && (info.Version == "" || info.Version == "dev") {
		info.Version = version
	}
	cli.Version = info.CLIVersion()
	os.Exit(cli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
