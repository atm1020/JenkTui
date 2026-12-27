package main

import (
	"context"
	"os"

	"github.com/atm1020/jenktui/src/cli"
)

func main() {
	os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}
