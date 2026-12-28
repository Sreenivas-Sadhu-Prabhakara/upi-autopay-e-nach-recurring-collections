// Command upi-autopay-e-nach-recurring-collections keeps a register of the
// recurring-payment mandates a small business collects through (UPI AutoPay,
// e-NACH, card and wallet e-mandates in India; GCash, Maya and bank
// auto-debit in the Philippines), lays out the debit calendar they imply,
// reconciles what was collected against what was due, and works out the
// next dunning step — retry, fresh pay link or new mandate — when a debit
// fails.
//
// It is one binary with no dependencies outside the Go standard library. It
// serves a small web interface on the loopback address and stores everything
// in one JSON file on the same machine. It makes no outbound network
// connection: it never talks to a bank, NPCI, a gateway or WhatsApp. Messages
// are prepared for the owner to send from their own phone.
package main

import (
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"time"
)

//go:embed web
var webFiles embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "address to listen on; loopback only unless you deliberately change it")
	data := flag.String("data", "./upi-autopay-e-nach-recurring-collections-data.json", "path to the local data file")
	flag.Parse()
	if err := run(*addr, *data); err != nil {
		log.Fatalf("upi-autopay-e-nach-recurring-collections: %v", err)
	}
}

func run(addr, data string) error {
	store, err := OpenStore(data)
	if err != nil {
		return err
	}
	ui, err := fs.Sub(webFiles, "web")
	if err != nil {
		return fmt.Errorf("could not open the embedded interface: %w", err)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("could not listen on %s: %w", addr, err)
	}
	server := &http.Server{
		Handler:           NewServer(store, ui, time.Now),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	out := log.New(os.Stdout, "", 0)
	out.Printf("UPI AutoPay / e-NACH recurring-collections manager")
	out.Printf("  open      http://%s", listener.Addr().String())
	out.Printf("  data file %s", store.Path())
	out.Printf("  offline   nothing is sent anywhere; stop with Ctrl-C")
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
