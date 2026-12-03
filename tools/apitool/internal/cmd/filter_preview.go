// Copyright 2026 The Agent Substrate Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"go.ate.dev/substrate/tools/apitool/internal/previewfilter"
)

const ateapiPackage = "substrate.ateapi.v1"

var (
	filterIn  string
	filterOut string
)

var filterPreviewCmd = &cobra.Command{
	Use:   "filter-preview",
	Short: "Strip preview-gated ateapi elements from a protobuf descriptor set",
	Long: `Strip preview-gated RPCs, preview-gated fields, and types reachable only from
them out of a binary FileDescriptorSet (or Buf image) for substrate.ateapi.v1.
Other packages pass through unchanged.

hack/verify/proto-breaking.sh runs this on the baseline release descriptor set
before handing it to buf breaking.`,
	RunE:          runFilterPreview,
	SilenceUsage:  true,
	SilenceErrors: true,
}

func init() {
	filterPreviewCmd.Flags().StringVar(&filterIn, "in", "", "input binary FileDescriptorSet or Buf image")
	filterPreviewCmd.Flags().StringVar(&filterOut, "out", "", "output path for the filtered descriptor set")
	_ = filterPreviewCmd.MarkFlagRequired("in")
	_ = filterPreviewCmd.MarkFlagRequired("out")
	rootCmd.AddCommand(filterPreviewCmd)
}

func runFilterPreview(cmd *cobra.Command, args []string) error {
	raw, err := os.ReadFile(filterIn)
	if err != nil {
		return fmt.Errorf("while reading %s: %w", filterIn, err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &fds); err != nil {
		return fmt.Errorf("while decoding %s: %w", filterIn, err)
	}
	filtered, err := previewfilter.Filter(&fds, ateapiPackage)
	if err != nil {
		return err
	}
	encoded, err := proto.Marshal(filtered)
	if err != nil {
		return fmt.Errorf("while encoding filtered descriptor set: %w", err)
	}
	if err := os.WriteFile(filterOut, encoded, 0o644); err != nil {
		return fmt.Errorf("while writing %s: %w", filterOut, err)
	}
	return nil
}
