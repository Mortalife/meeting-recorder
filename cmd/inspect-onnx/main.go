// Command inspect-onnx prints the input/output signature and custom metadata
// of an ONNX graph. Model cards are frequently wrong about tensor shapes and
// element types; this asks the runtime instead of trusting the prose.
package main

import (
	"flag"
	"fmt"
	"os"

	ort "github.com/yalue/onnxruntime_go"

	"meeting-recorder/internal/ortlib"
	"meeting-recorder/internal/paths"
)

func main() {
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: inspect-onnx <model.onnx>")
		os.Exit(2)
	}
	if err := run(flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(path string) error {
	cache, err := paths.CacheDir()
	if err != nil {
		return err
	}
	if err := ortlib.Init(cache); err != nil {
		return err
	}
	defer ortlib.Shutdown()

	inputs, outputs, err := ort.GetInputOutputInfo(path)
	if err != nil {
		return fmt.Errorf("read signature: %w", err)
	}
	describe("inputs", inputs)
	describe("outputs", outputs)

	meta, err := ort.GetModelMetadata(path)
	if err != nil {
		return fmt.Errorf("read metadata: %w", err)
	}
	defer meta.Destroy()

	keys, err := meta.GetCustomMetadataMapKeys()
	if err != nil {
		return fmt.Errorf("read metadata keys: %w", err)
	}
	fmt.Println("\nmetadata:")
	for _, key := range keys {
		value, _, err := meta.LookupCustomMetadataMap(key)
		if err != nil {
			return fmt.Errorf("read metadata %q: %w", key, err)
		}
		fmt.Printf("  %-24s %s\n", key, value)
	}
	return nil
}

func describe(label string, infos []ort.InputOutputInfo) {
	fmt.Printf("%s:\n", label)
	for _, info := range infos {
		fmt.Printf("  %-28s %-10s %v\n", info.Name, info.DataType, info.Dimensions)
	}
}
