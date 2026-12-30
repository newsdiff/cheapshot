package provider

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/newsdiff/cheapshot/internal/jsonl"
	"github.com/newsdiff/cheapshot/internal/output"
)

// SaveResults writes a batch's result lines to outputPath. What arrived before an error is kept:
// when one of two files can never be fetched, a retry would throw the other's answers away each time.
func SaveResults(outputPath string, write func(io.Writer) (succeeded, failed int, err error)) (*ResultSummary, error) {
	out, err := output.Create(outputPath)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriter(out)
	succeeded, failed, err := write(bw)
	if err = errors.Join(err, bw.Flush()); err != nil {
		partial, _ := output.Finish(out, outputPath, false, false)
		if partial != "" {
			err = fmt.Errorf("%w; what arrived is in %s", err, partial)
		}
		return nil, err
	}
	dest, err := output.Finish(out, outputPath, true, succeeded > 0)
	if err != nil {
		return nil, err
	}
	return &ResultSummary{OutputPath: dest, Succeeded: succeeded, Failed: failed, Total: succeeded + failed}, nil
}

// CopyResults counts a line as succeeded when answeredID gives its id. A second answer to one
// request counts as failed: as a success it would hide a request without any.
func CopyResults(dst io.Writer, src io.Reader, answeredID func(line []byte) string) (succeeded, failed int, err error) {
	answered := make(map[string]bool)
	scanner := jsonl.NewScanner(src)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if id := answeredID(line); id != "" && !answered[id] {
			answered[id] = true
			succeeded++
		} else {
			failed++
		}
		if _, err := fmt.Fprintf(dst, "%s\n", line); err != nil {
			return succeeded, failed, err
		}
	}
	return succeeded, failed, scanner.Err()
}
