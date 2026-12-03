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

package previewfilter_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/bufbuild/protocompile"
	"github.com/bufbuild/protocompile/protoutil"
	"github.com/google/go-cmp/cmp"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"go.ate.dev/substrate/api/ateapi/v1"
	"go.ate.dev/substrate/tools/apitool/internal/previewfilter"
)

const testAnnotationDefs = `
import "google/protobuf/descriptor.proto";

extend google.protobuf.MessageOptions {
  ResourceAnnotation resource = 50000;
}
extend google.protobuf.MethodOptions {
  MethodAnnotation method = 50000;
}
extend google.protobuf.FieldOptions {
  FieldAnnotation field = 50000;
}
message ResourceAnnotation {
  repeated string parents = 1;
  bool singleton = 2;
  Scope scope = 3;
  string plural = 4;
}
message MethodAnnotation {
  string resource = 1;
  MethodPreviewGate preview_gate = 2;
}
message MethodPreviewGate {
  string name = 1;
}
message FieldAnnotation {
  FieldPreviewGate preview_gate = 1;
}
message FieldPreviewGate {
  string name = 1;
  bool allow_when_disabled = 2;
}
enum Scope {
  SCOPE_UNSPECIFIED = 0;
  SCOPE_ATESPACE = 1;
}
`

func compileSet(t *testing.T, sources map[string]string, entrypoints ...string) *descriptorpb.FileDescriptorSet {
	t.Helper()
	compiler := protocompile.Compiler{
		Resolver: protocompile.WithStandardImports(&protocompile.SourceResolver{
			Accessor: protocompile.SourceAccessorFromMap(sources),
		}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	linked, err := compiler.Compile(t.Context(), entrypoints...)
	if err != nil {
		t.Fatalf("compiling fixture: %v", err)
	}
	seen := map[string]bool{}
	fds := &descriptorpb.FileDescriptorSet{}
	var add func(protoreflect.FileDescriptor)
	add = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		imports := fd.Imports()
		for i := range imports.Len() {
			add(imports.Get(i).FileDescriptor)
		}
		fds.File = append(fds.File, protoutil.ProtoFromFileDescriptor(fd))
	}
	for _, f := range linked {
		add(f)
	}
	// Round-trip through protobuf wire encoding as buf build -> apitool does.
	raw, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshaling fixture FileDescriptorSet: %v", err)
	}
	var decoded descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshaling fixture FileDescriptorSet: %v", err)
	}
	return &decoded
}

func fileByName(t *testing.T, fds *descriptorpb.FileDescriptorSet, name string) *descriptorpb.FileDescriptorProto {
	t.Helper()
	for _, f := range fds.GetFile() {
		if f.GetName() == name {
			return f
		}
	}
	t.Fatalf("file %q not found in FileDescriptorSet", name)
	return nil
}

func messageNames(fdp *descriptorpb.FileDescriptorProto) []string {
	var names []string
	for _, m := range fdp.GetMessageType() {
		names = append(names, m.GetName())
	}
	return names
}

func enumNames(fdp *descriptorpb.FileDescriptorProto) []string {
	var names []string
	for _, e := range fdp.GetEnumType() {
		names = append(names, e.GetName())
	}
	return names
}

func methodNames(fdp *descriptorpb.FileDescriptorProto, svcName string) []string {
	for _, s := range fdp.GetService() {
		if s.GetName() == svcName {
			var names []string
			for _, m := range s.GetMethod() {
				names = append(names, m.GetName())
			}
			return names
		}
	}
	return nil
}

func fieldNames(t *testing.T, fdp *descriptorpb.FileDescriptorProto, msgName string) []string {
	t.Helper()
	for _, m := range fdp.GetMessageType() {
		if m.GetName() == msgName {
			var names []string
			for _, f := range m.GetField() {
				names = append(names, f.GetName())
			}
			return names
		}
	}
	t.Fatalf("message %q not found in %s", msgName, fdp.GetName())
	return nil
}

func TestFilter_StructuredOptions(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;
` + testAnnotationDefs + `
service Control {
  rpc GetWidget(GetWidgetRequest) returns (Widget) {
    option (method).resource = "Widget";
  }
  rpc CreatePreviewThing(CreatePreviewThingRequest) returns (PreviewThing) {
    option (method) = {
      resource: "PreviewThing"
      preview_gate: { name: "PreviewThings" }
    };
  }
}

service WorkerService {
  rpc ReportWorker(WorkerReport) returns (WorkerReport);
}

message GetWidgetRequest { string name = 1; }
message Widget {
  option (resource) = { scope: SCOPE_ATESPACE plural: "Widgets" };
  string name = 1;
  SharedRule ga_rule = 2;
  PreviewVolumes external_volumes = 3 [ (field).preview_gate = { name: "ExternalVolumes" allow_when_disabled: true } ];
  PreviewPolicy preview_policy = 4 [ (field).preview_gate.name = "PreviewPolicy" ];
}

message PreviewVolumes { repeated PreviewVolumeStatus volumes = 1; }
message PreviewVolumeStatus { string id = 1; PreviewMode mode = 2; }
enum PreviewMode { PREVIEW_MODE_UNSPECIFIED = 0; }

message PreviewPolicy { repeated SharedRule rules = 1; }
message SharedRule { string host = 1; }

message CreatePreviewThingRequest { PreviewThing thing = 1; }
message PreviewThing {
  option (resource) = { scope: SCOPE_ATESPACE plural: "PreviewThings" };
  string name = 1;
}

message WorkerReport { string worker_id = 1; }
message Standalone { string note = 1; }
`,
	}, "api.proto")

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	fdp := fileByName(t, got, "api.proto")

	if diff := cmp.Diff([]string{"GetWidget"}, methodNames(fdp, "Control")); diff != "" {
		t.Errorf("Control methods mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"ReportWorker"}, methodNames(fdp, "WorkerService")); diff != "" {
		t.Errorf("WorkerService methods mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"name", "ga_rule"}, fieldNames(t, fdp, "Widget")); diff != "" {
		t.Errorf("Widget fields mismatch (-want +got):\n%s", diff)
	}

	gotMsgs := messageNames(fdp)
	for _, wantKept := range []string{
		"ResourceAnnotation", "MethodAnnotation", "MethodPreviewGate",
		"FieldAnnotation", "FieldPreviewGate",
		"GetWidgetRequest", "Widget", "SharedRule", "WorkerReport", "Standalone",
	} {
		if !slices.Contains(gotMsgs, wantKept) {
			t.Errorf("message %q was dropped, want kept (have %v)", wantKept, gotMsgs)
		}
	}
	for _, wantDropped := range []string{
		"PreviewVolumes", "PreviewVolumeStatus", "PreviewPolicy",
		"CreatePreviewThingRequest", "PreviewThing",
	} {
		if slices.Contains(gotMsgs, wantDropped) {
			t.Errorf("message %q was kept, want dropped", wantDropped)
		}
	}

	gotEnums := enumNames(fdp)
	if !slices.Contains(gotEnums, "Scope") {
		t.Errorf("enum Scope was dropped, want kept")
	}
	if slices.Contains(gotEnums, "PreviewMode") {
		t.Errorf("enum PreviewMode was kept, want dropped")
	}
	if fdp.GetSourceCodeInfo() != nil {
		t.Errorf("SourceCodeInfo was not cleared on modified baseline file")
	}
}

func TestFilter_LegacyComments(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;

service Control {
  rpc GetActor(Actor) returns (Actor);
}

message Actor {
  // Actor name. Prose mentioning +ate:preview=ExternalVolumes is not a directive.
  string name = 1;

  // +ate:preview=ExternalVolumes
  LegacyVolumes external_volumes = 2;

  // +ate:preview=
  string malformed_not_preview = 3;
}

message LegacyVolumes {
  repeated LegacyVolumeStatus volumes = 1;
}

message LegacyVolumeStatus {
  string name = 1;
}
`,
	}, "api.proto")

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	fdp := fileByName(t, got, "api.proto")

	if diff := cmp.Diff([]string{"name", "malformed_not_preview"}, fieldNames(t, fdp, "Actor")); diff != "" {
		t.Errorf("Actor fields mismatch (-want +got):\n%s", diff)
	}
	gotMsgs := messageNames(fdp)
	if diff := cmp.Diff([]string{"Actor"}, gotMsgs); diff != "" {
		t.Errorf("messages mismatch (-want +got):\n%s", diff)
	}
}

func TestFilter_MapAndOptionalFields(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;
` + testAnnotationDefs + `
service Control {
  rpc GetWidget(Widget) returns (Widget);
}

message Widget {
  optional string before = 1;
  optional string preview_opt = 2 [ (field).preview_gate.name = "Opt" ];
  optional string after = 3;

  map<string, string> ga_labels = 4;
  map<string, PreviewVal> preview_map = 5 [ (field).preview_gate.name = "Map" ];

  oneof choice {
    string ga_branch = 6;
    string preview_branch = 7 [ (field).preview_gate.name = "Choice" ];
  }
  oneof all_preview {
    string p1 = 8 [ (field).preview_gate.name = "Choice" ];
  }
}

message PreviewVal { string v = 1; }
`,
	}, "api.proto")

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	files, err := protodesc.NewFiles(got)
	if err != nil {
		t.Fatalf("protodesc.NewFiles() on filtered set failed: %v", err)
	}
	fd, err := files.FindFileByPath("api.proto")
	if err != nil {
		t.Fatalf("FindFileByPath() error = %v", err)
	}

	widget := fd.Messages().ByName("Widget")
	var gotFields []string
	for i := range widget.Fields().Len() {
		f := widget.Fields().Get(i)
		gotFields = append(gotFields, string(f.Name()))
	}
	if diff := cmp.Diff([]string{"before", "after", "ga_labels", "ga_branch"}, gotFields); diff != "" {
		t.Errorf("Widget fields mismatch (-want +got):\n%s", diff)
	}
	if !widget.Fields().ByName("after").HasOptionalKeyword() {
		t.Errorf("after lost proto3 optional presence after oneof compaction")
	}
	if oneof := widget.Fields().ByName("ga_branch").ContainingOneof(); oneof == nil || oneof.Name() != "choice" {
		t.Errorf("ga_branch containing oneof = %v, want choice", oneof)
	}
	if widget.Oneofs().ByName("all_preview") != nil {
		t.Errorf("empty oneof all_preview was not dropped")
	}

	fdp := fileByName(t, got, "api.proto")
	var nestedNames []string
	for _, m := range fdp.GetMessageType() {
		if m.GetName() == "Widget" {
			for _, nt := range m.GetNestedType() {
				nestedNames = append(nestedNames, nt.GetName())
			}
		}
	}
	if diff := cmp.Diff([]string{"GaLabelsEntry"}, nestedNames); diff != "" {
		t.Errorf("Widget nested map entries mismatch (-want +got):\n%s", diff)
	}
	if slices.Contains(messageNames(fdp), "PreviewVal") {
		t.Errorf("PreviewVal was kept, want dropped")
	}
}

func TestFilter_NestedTypes(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;
` + testAnnotationDefs + `
service Control {
  rpc GetWidget(Widget) returns (Widget);
}

message Widget {
  message GaSub { string a = 1; }
  message PreviewSub { string b = 1; }
  enum GaKind { GA_KIND_UNSPECIFIED = 0; }
  enum PreviewKind { PREVIEW_KIND_UNSPECIFIED = 0; }

  GaSub ga_sub = 1;
  GaKind ga_kind = 2;
  PreviewSub preview_sub = 3 [ (field).preview_gate.name = "Sub" ];
  PreviewKind preview_kind = 4 [ (field).preview_gate.name = "Sub" ];

  // References a nested type defined inside an otherwise-preview outer message.
  PreviewOuter.SharedInner shared_inner = 5;
  PreviewOuter preview_outer = 6 [ (field).preview_gate.name = "Outer" ];
}

message PreviewOuter {
  message SharedInner { string x = 1; }
  OuterLeaf leaf = 1;
}
message OuterLeaf { string y = 1; }
`,
	}, "api.proto")

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	fdp := fileByName(t, got, "api.proto")

	var nestedMsgs, nestedEnums []string
	for _, m := range fdp.GetMessageType() {
		if m.GetName() == "Widget" {
			for _, nt := range m.GetNestedType() {
				nestedMsgs = append(nestedMsgs, nt.GetName())
			}
			for _, ne := range m.GetEnumType() {
				nestedEnums = append(nestedEnums, ne.GetName())
			}
		}
	}
	if diff := cmp.Diff([]string{"GaSub"}, nestedMsgs); diff != "" {
		t.Errorf("Widget nested messages mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"GaKind"}, nestedEnums); diff != "" {
		t.Errorf("Widget nested enums mismatch (-want +got):\n%s", diff)
	}
	// PreviewOuter and OuterLeaf stay because GA Widget references PreviewOuter.SharedInner.
	for _, wantKept := range []string{"PreviewOuter", "OuterLeaf"} {
		if !slices.Contains(messageNames(fdp), wantKept) {
			t.Errorf("message %q was dropped, want kept to preserve PreviewOuter.SharedInner", wantKept)
		}
	}
}

func TestFilter_OtherPackagesAndCrossPackageImport(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"target.proto": `syntax = "proto3";
package test.v1;
` + testAnnotationDefs + `
service Control {
  rpc GetWidget(Widget) returns (Widget);
}
message Widget {
  CrossRef cross = 1 [ (field).preview_gate.name = "X" ];
  TargetOnlyPreview dropped = 2 [ (field).preview_gate.name = "X" ];
}
message CrossRef { string id = 1; }
message TargetOnlyPreview { string id = 1; }
`,
		"other.proto": `syntax = "proto3";
package other.v1;
import "target.proto";

// Other comment must stay intact.
message Consumer {
  test.v1.CrossRef ref = 1;
}
`,
	}, "target.proto", "other.proto")

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}

	targetFDP := fileByName(t, got, "target.proto")
	if !slices.Contains(messageNames(targetFDP), "CrossRef") {
		t.Errorf("CrossRef was dropped despite being referenced by other.proto")
	}
	if slices.Contains(messageNames(targetFDP), "TargetOnlyPreview") {
		t.Errorf("TargetOnlyPreview was kept, want dropped")
	}

	otherFDP := fileByName(t, got, "other.proto")
	if otherFDP.GetSourceCodeInfo() == nil {
		t.Errorf("SourceCodeInfo was unexpectedly cleared on non-target file other.proto")
	}
}

func TestFilter_PreservesBufImageExtensions(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;
service Control { rpc Get(Msg) returns (Msg); }
message Msg { string a = 1; }
`,
	}, "api.proto")

	// Append synthetic unknown fields matching Buf's ImageExtension (field 2 on
	// FileDescriptorSet) and FileDescriptorProto buf_extension (field 8042).
	imgExt := protowire.AppendTag(nil, 2, protowire.BytesType)
	imgExt = protowire.AppendBytes(imgExt, []byte{0x08, 0x01})
	fds.ProtoReflect().SetUnknown(imgExt)

	fileExt := protowire.AppendTag(nil, 8042, protowire.BytesType)
	fileExt = protowire.AppendBytes(fileExt, []byte{0x08, 0x01})
	fds.File[0].ProtoReflect().SetUnknown(fileExt)

	got, err := previewfilter.Filter(fds, "test.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	if diff := cmp.Diff(imgExt, []byte(got.ProtoReflect().GetUnknown())); diff != "" {
		t.Errorf("FileDescriptorSet unknown fields changed (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(fileExt, []byte(got.File[0].ProtoReflect().GetUnknown())); diff != "" {
		t.Errorf("FileDescriptorProto unknown fields changed (-want +got):\n%s", diff)
	}
}

func TestFilter_UnknownAnnotationFails(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api.proto": `syntax = "proto3";
package test.v1;
import "google/protobuf/descriptor.proto";
extend google.protobuf.FieldOptions {
  string unknown_opt = 50099;
}
message Widget {
  string name = 1 [ (unknown_opt) = "x" ];
}
`,
	}, "api.proto")

	_, err := previewfilter.Filter(fds, "test.v1")
	if err == nil || !strings.Contains(err.Error(), "doesn't know") {
		t.Errorf("Filter() error = %v, want unknown-option error", err)
	}
}

func TestFilter_CurrentAteapiSource(t *testing.T) {
	fds := compileSet(t, map[string]string{
		"api/ateapi/v1/ateapi.proto": ateapi.Source,
	}, "api/ateapi/v1/ateapi.proto")

	got, err := previewfilter.Filter(fds, "substrate.ateapi.v1")
	if err != nil {
		t.Fatalf("Filter() error = %v", err)
	}
	fdp := fileByName(t, got, "api/ateapi/v1/ateapi.proto")

	if slices.Contains(fieldNames(t, fdp, "ActorStatus"), "external_volumes") {
		t.Errorf("ActorStatus.external_volumes was kept, want dropped")
	}
	if slices.Contains(fieldNames(t, fdp, "Volume"), "external") {
		t.Errorf("Volume.external was kept, want dropped")
	}
	if slices.Contains(fieldNames(t, fdp, "ActorTemplate"), "golden_egress_policy") {
		t.Errorf("ActorTemplate.golden_egress_policy was kept, want dropped")
	}
	if slices.Contains(fieldNames(t, fdp, "SnapshotConfig"), "storage_location") {
		t.Errorf("SnapshotConfig.storage_location was kept, want dropped")
	}

	gotMsgs := messageNames(fdp)
	for _, wantDropped := range []string{
		"ExternalVolumes", "ExternalVolumeStatus",
		"ExternalVolumeSource", "ExternalVolumeTemplate",
		"EgressPolicyTemplate",
	} {
		if slices.Contains(gotMsgs, wantDropped) {
			t.Errorf("preview-only message %q was kept, want dropped", wantDropped)
		}
	}
	for _, wantKept := range []string{
		"Actor", "ActorStatus", "ActorTemplate", "EgressPolicy", "EgressRule",
		"ResourceAnnotation", "MethodAnnotation", "FieldAnnotation",
		"AcquireWorkerEpochRequest",
	} {
		if !slices.Contains(gotMsgs, wantKept) {
			t.Errorf("GA message %q was dropped, want kept", wantKept)
		}
	}
	if slices.Contains(methodNames(fdp, "Control"), "CreateCsiDriver") {
		t.Errorf("preview RPC Control.CreateCsiDriver was kept, want dropped")
	}
	if !slices.Contains(methodNames(fdp, "WorkerService"), "AcquireWorkerEpoch") {
		t.Errorf("GA RPC WorkerService.AcquireWorkerEpoch was dropped, want kept")
	}
}
