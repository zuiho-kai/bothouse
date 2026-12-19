package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

func main() {
	var options livestream.PreviewOptions
	flag.StringVar(&options.AllowFrom, "allow-from", "", "comma-separated viewer IDs or all")
	flag.StringVar(&options.Pet, "pet", "main", "preview pet ID")
	flag.StringVar(&options.Pets, "pets", "", "comma-separated public stage pet IDs")
	flag.StringVar(&options.Model.Topic, "topic", "", "current public topic to return to after an answer")
	flag.StringVar(&options.Model.Name, "model", "", "local chat model name")
	flag.IntVar(&options.Model.Port, "model-port", 0, "loopback chat model port")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	output := json.NewEncoder(os.Stdout)
	err := livestream.Preview(context.Background(), os.Stdin, options, func(_ context.Context, cue livestream.SayCue) error {
		return output.Encode(cue)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
