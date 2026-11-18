package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// headerList is a repeatable -header flag: -header 'Name: value'.
type headerList []string

func (h *headerList) String() string { return strings.Join(*h, ",") }

func (h *headerList) Set(v string) error {
	if _, _, ok := strings.Cut(v, ":"); !ok {
		return fmt.Errorf("header must be 'Name: value', got %q", v)
	}
	*h = append(*h, v)
	return nil
}

func main() {
	url := flag.String("url", "http://127.0.0.1:8081/healthz", "target URL")
	method := flag.String("method", "GET", "HTTP method")
	file := flag.String("file", "", "request body file")
	media := flag.String("type", "application/json", "request media type")
	expect := flag.Int("expect", 200, "expected HTTP status; mismatch exits nonzero")
	var hdrs headerList
	flag.Var(&hdrs, "header", "request header 'Name: value'; may be repeated (Week 7 addition)")
	flag.Parse()
	var b []byte
	var e error
	if *file != "" {
		b, e = os.ReadFile(*file)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
	}
	r, e := http.NewRequest(*method, *url, bytes.NewReader(b))
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	if *file != "" {
		r.Header.Set("Content-Type", *media)
	}
	for _, hv := range hdrs {
		k, v, _ := strings.Cut(hv, ":")
		r.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
	}
	resp, e := (&http.Client{Timeout: 3 * time.Second}).Do(r)
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	defer resp.Body.Close()
	data, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if e != nil || len(data) > 1<<20 {
		fmt.Fprintln(os.Stderr, "response unreadable or too large")
		os.Exit(1)
	}
	fmt.Printf("HTTP %d\nContent-Type: %s\n%s", resp.StatusCode, resp.Header.Get("Content-Type"), data)
	if resp.StatusCode != *expect {
		fmt.Fprintf(os.Stderr, "expected %d\n", *expect)
		os.Exit(1)
	}
}
