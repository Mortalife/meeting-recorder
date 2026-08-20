// Command list-devices prints the capture endpoints the recorder can use.
package main

import (
	"fmt"
	"os"

	"meeting-recorder/internal/audio"
)

func main() {
	engine, err := audio.NewEngine()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer engine.Close()

	for _, src := range []audio.Source{audio.SourceMic, audio.SourceSystem} {
		fmt.Printf("== %s ==\n", src)
		devices, err := engine.Devices(src)
		if err != nil {
			fmt.Fprintln(os.Stderr, "  error:", err)
			continue
		}
		if len(devices) == 0 {
			fmt.Println("  (none found)")
		}
		for _, d := range devices {
			marker := " "
			if d.IsDefault {
				marker = "*"
			}
			fmt.Printf("  %s %s\n", marker, d.Name)
		}
	}
}
