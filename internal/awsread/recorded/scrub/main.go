// Command scrub writes the scrubbed recording of the raw files of one
// deploy/aws-lab/record.sh run to standard output:
//
//	go run ./internal/awsread/recorded/scrub <raw directory>
//
// Public IPv4 addresses of instances, interfaces and NAT gateways are written
// as addresses of 203.0.113.0/24. A public CIDR other than 0.0.0.0/0 is an
// error.
package main

import (
	"fmt"
	"os"

	"github.com/Soo-de/suiro/internal/awsread/recorded"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: scrub <raw directory>")
	}
	document, err := recorded.Scrub(os.DirFS(args[0]))
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(document)
	return err
}
