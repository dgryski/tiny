package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/dgryski/go-sip13"
	"github.com/pin/tftp/v3"
	coap "github.com/plgd-dev/go-coap/v3"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/mux"
)

const (
	sipKey0 uint64 = 0x0706050403020100
	sipKey1 uint64 = 0x0f0e0d0c0b0a0908
)

func main() {
	tftpAddr := flag.String("tftp", ":6969", "TFTP UDP listen address")
	coapAddr := flag.String("coap", ":5683", "CoAP UDP listen address")
	dir := flag.String("dir", ".", "directory to serve")
	flag.Parse()

	cfgPath := filepath.Join(*dir, "config.txt")
	cfgData, err := os.ReadFile(cfgPath)
	if err == nil {
		fmt.Printf("Serving %s (%d bytes), SipHash-1-3: %016x\n", cfgPath, len(cfgData), sip13.Sum64(sipKey0, sipKey1, cfgData))
	}
	if matches, _ := filepath.Glob(filepath.Join(*dir, "*.conf")); len(matches) > 0 {
		for _, p := range matches {
			if data, err := os.ReadFile(p); err == nil {
				fmt.Printf("Serving %s (%d bytes), SipHash-1-3: %016x\n", p, len(data), sip13.Sum64(sipKey0, sipKey1, data))
			}
		}
	}

	errCh := make(chan error, 2)

	go func() {
		errCh <- runTFTP(*tftpAddr, *dir)
	}()
	go func() {
		errCh <- runCoAP(*coapAddr, cfgData)
	}()

	log.Fatal(<-errCh)
}

func runTFTP(addr, dir string) error {
	readHandler := func(filename string, rf io.ReaderFrom) error {
		clean := filepath.Clean(filename)
		if filepath.IsAbs(clean) || clean == ".." || len(clean) >= 3 && clean[:3] == "../" {
			return os.ErrPermission
		}
		path := filepath.Join(dir, clean)
		data, err := os.ReadFile(path)
		if err != nil {
			log.Printf("TFTP RRQ %q: %v", filename, err)
			return err
		}
		if t, ok := rf.(tftp.OutgoingTransfer); ok {
			t.SetSize(int64(len(data)))
		}
		n, err := rf.ReadFrom(bytes.NewReader(data))
		if err != nil {
			log.Printf("TFTP RRQ %q failed after %d bytes: %v", filename, n, err)
			return err
		}
		log.Printf("TFTP RRQ %q: sent %d bytes", filename, n)
		return nil
	}

	s := tftp.NewServer(readHandler, nil)
	s.EnableSinglePort()
	s.SetTimeout(5 * time.Second)

	log.Printf("Single-port TFTP server listening on %s (dir=%s)", addr, dir)
	return s.ListenAndServe(addr)
}

func runCoAP(addr string, cfgData []byte) error {
	handleTemp := mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
		board := r.RouteParams.Vars["board"]
		var body []byte
		if r.Body() != nil {
			var err error
			body, err = io.ReadAll(r.Body())
			if err != nil {
				log.Printf("CoAP temp[%s] read body error: %v", board, err)
				_ = w.SetResponse(codes.BadRequest, message.TextPlain, bytes.NewReader([]byte("bad body")))
				return
			}
		}
		log.Printf("TEMP board=%s remote=%v code=%v payload=%q", board, w.Conn().RemoteAddr(), r.Code(), string(body))
		reply := fmt.Sprintf("ack:%s:%s", board, string(body))
		if err := w.SetResponse(codes.Changed, message.TextPlain, bytes.NewReader([]byte(reply))); err != nil {
			log.Printf("CoAP set response: %v", err)
		}
	})

	r := mux.NewRouter()
	r.Use(func(next mux.Handler) mux.Handler {
		return mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
			log.Printf("CoAP %v %v from %v", r.Code(), r.String(), w.Conn().RemoteAddr())
			next.ServeCOAP(w, r)
		})
	})
	if len(cfgData) > 0 {
		r.Handle("/config.txt", mux.HandlerFunc(func(w mux.ResponseWriter, r *mux.Message) {
			if err := w.SetResponse(codes.Content, message.TextPlain, bytes.NewReader(cfgData)); err != nil {
				log.Printf("CoAP set response: %v", err)
			}
		}))
	}
	r.Handle("/temp/{board}", handleTemp)

	log.Printf("CoAP server listening on %s", addr)
	return coap.ListenAndServe("udp", addr, r)
}
