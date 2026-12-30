// Example k5250 client: connect to a TN5250 host and interact with the screen.
//
//	go run ./cmd/k5250 [-model 0|1] [-lu NAME] [-debug] host:port
//
// Type text and press Enter to send. The client waits for the keyboard to
// unlock before sending. Ctrl+D (EOF on stdin) quits.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

func main() {
	model := flag.Int("model", 0, "5250 model: 0 (24x80) or 1 (27x132)")
	lu := flag.String("lu", "", "logical unit name")
	debug := flag.Bool("debug", false, "verbose Telnet negotiation logging")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintf(os.Stderr, "usage: k5250 [-model 0|1] [-lu NAME] [-debug] host:port\n")
		os.Exit(2)
	}
	address := flag.Arg(0)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	s, err := kalium5250.Dial(ctx, kalium5250.Config{
		Address: address,
		Model:   *model,
		LUName:  *lu,
		Debug:   *debug,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "dial: %v\n", err)
		os.Exit(1)
	}
	defer s.Close()

	fmt.Printf("Connected to %s (model %d, TN5250E=%v)\n", address, s.Model(), s.TN5250E())

	// unlocked is closed whenever the keyboard becomes unlocked, so the input
	// goroutine knows it is safe to type.
	unlocked := make(chan struct{}, 1)

	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			line := scanner.Text()
			// Wait for the keyboard to be unlocked before typing.
			select {
			case <-unlocked:
			case <-ctx.Done():
				return
			}
			if err := s.Type(line); err != nil {
				fmt.Fprintf(os.Stderr, "type: %v\n", err)
				return
			}
			if err := s.Enter(); err != nil {
				fmt.Fprintf(os.Stderr, "enter: %v\n", err)
				return
			}
		}
	}()

	for {
		select {
		case <-s.Updates():
			sc := s.Snapshot()
			fmt.Print("\033[2J\033[H") // clear screen, move to home
			fmt.Print(sc.Text())
			fmt.Printf("\n--- Lock=%v Insert=%v Cursor=(%d,%d) TN5250E=%v ---\n",
				sc.Lock, sc.Insert, sc.Cursor/sc.Cols, sc.Cursor%sc.Cols, s.TN5250E())
			if sc.Lock == kalium5250.Unlocked {
				select {
				case unlocked <- struct{}{}:
				default:
				}
			}
			if err := s.Err(); err != nil {
				fmt.Fprintf(os.Stderr, "session error: %v\n", err)
				return
			}
		case <-s.Done():
			if err := s.Err(); err != nil {
				fmt.Printf("Session ended: %v\n", err)
			} else {
				fmt.Println("Session ended.")
			}
			return
		case <-ctx.Done():
			fmt.Println("Interrupted.")
			return
		}
	}
}
