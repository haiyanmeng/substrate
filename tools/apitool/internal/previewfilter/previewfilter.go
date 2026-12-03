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

// Package previewfilter strips preview-gated RPCs, preview-gated fields, and
// types reachable only from them from a protobuf FileDescriptorSet.
package previewfilter

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	"go.ate.dev/substrate/tools/apitool/internal/model"
)

// Filter returns a copy of fds with preview-gated RPCs, preview-gated fields,
// and types reachable only from them removed from every file in targetPackage.
// Files in other packages pass through unchanged.
func Filter(fds *descriptorpb.FileDescriptorSet, targetPackage string) (*descriptorpb.FileDescriptorSet, error) {
	out := proto.Clone(fds).(*descriptorpb.FileDescriptorSet)

	var targetIndices []int
	targetSet := map[string]bool{}
	for i, fdp := range out.GetFile() {
		if fdp.GetPackage() == targetPackage {
			targetIndices = append(targetIndices, i)
			targetSet[fdp.GetName()] = true
		}
	}
	if len(targetIndices) == 0 {
		return out, nil
	}

	files, err := protodesc.NewFiles(out)
	if err != nil {
		return nil, fmt.Errorf("while building descriptors: %w", err)
	}

	messagesByName := map[protoreflect.FullName]model.Message{}
	enumsByName := map[protoreflect.FullName]model.Enum{}
	previewMethods := map[protoreflect.FullName]bool{}
	previewFields := map[protoreflect.FullName]bool{}

	type targetFile struct {
		fdp *descriptorpb.FileDescriptorProto
		fd  protoreflect.FileDescriptor
		api *model.API
	}
	targets := make([]targetFile, 0, len(targetIndices))

	for _, idx := range targetIndices {
		fdp := out.File[idx]
		fd, err := files.FindFileByPath(fdp.GetName())
		if err != nil {
			return nil, fmt.Errorf("while looking up %s: %w", fdp.GetName(), err)
		}
		api, err := model.FromDescriptor(fd)
		if err != nil {
			return nil, fmt.Errorf("while reading %s: %w", fdp.GetName(), err)
		}
		targets = append(targets, targetFile{fdp: fdp, fd: fd, api: api})

		for _, svc := range api.Services {
			for _, m := range svc.Methods {
				if m.PreviewGate != "" || hasLegacyPreviewDirective(m.Comment) {
					previewMethods[svc.FullName.Append(m.Name)] = true
				}
			}
		}
		for _, m := range api.Messages {
			messagesByName[m.FullName] = m
			for _, f := range m.Fields {
				if f.PreviewGate != nil || hasLegacyPreviewDirective(f.Comment) {
					previewFields[m.FullName.Append(f.Name)] = true
				}
			}
		}
		for _, e := range api.Enums {
			enumsByName[e.FullName] = e
		}
	}

	reachableGA := map[protoreflect.FullName]bool{}

	var visitGA func(protoreflect.FullName)
	visitParent := func(name protoreflect.FullName) {
		var parent protoreflect.FullName
		if m, ok := messagesByName[name]; ok {
			parent = m.ParentFullName
		} else if e, ok := enumsByName[name]; ok {
			parent = e.ParentFullName
		}
		if parent != "" {
			visitGA(parent)
		}
	}

	visitGA = func(name protoreflect.FullName) {
		if name == "" || reachableGA[name] {
			return
		}
		if _, ok := enumsByName[name]; ok {
			reachableGA[name] = true
			visitParent(name)
			return
		}
		msg, ok := messagesByName[name]
		if !ok {
			return
		}
		reachableGA[name] = true
		visitParent(name)
		for _, f := range msg.Fields {
			if previewFields[msg.FullName.Append(f.Name)] {
				continue
			}
			visitGA(f.TypeFullName)
			visitGA(f.MapValueFullName)
		}
	}

	// Seed GA roots from non-preview RPCs and extensions in the target package.
	for _, tf := range targets {
		for _, svc := range tf.api.Services {
			for _, m := range svc.Methods {
				if previewMethods[svc.FullName.Append(m.Name)] {
					continue
				}
				visitGA(m.InputName)
				visitGA(m.OutputName)
			}
		}
		visitExtensions(tf.fd.Extensions(), visitGA)
		visitMessageExtensions(tf.fd.Messages(), visitGA)
	}

	// Seed GA roots from any non-target file that references targetPackage types.
	for _, fdp := range out.GetFile() {
		if targetSet[fdp.GetName()] {
			continue
		}
		fd, err := files.FindFileByPath(fdp.GetName())
		if err != nil {
			return nil, fmt.Errorf("while looking up %s: %w", fdp.GetName(), err)
		}
		visitFileReferences(fd, visitGA)
	}

	reachablePreview := map[protoreflect.FullName]bool{}
	var visitPreview func(protoreflect.FullName)
	visitPreview = func(name protoreflect.FullName) {
		if name == "" || reachablePreview[name] {
			return
		}
		if _, ok := enumsByName[name]; ok {
			reachablePreview[name] = true
			return
		}
		msg, ok := messagesByName[name]
		if !ok {
			return
		}
		reachablePreview[name] = true
		for _, f := range msg.Fields {
			visitPreview(f.TypeFullName)
			visitPreview(f.MapValueFullName)
		}
	}

	for _, tf := range targets {
		for _, svc := range tf.api.Services {
			for _, m := range svc.Methods {
				if previewMethods[svc.FullName.Append(m.Name)] {
					visitPreview(m.InputName)
					visitPreview(m.OutputName)
				}
			}
		}
		for _, m := range tf.api.Messages {
			for _, f := range m.Fields {
				if previewFields[m.FullName.Append(f.Name)] {
					visitPreview(f.TypeFullName)
					visitPreview(f.MapValueFullName)
				}
			}
		}
	}

	dropTypes := map[protoreflect.FullName]bool{}
	for name := range reachablePreview {
		if !reachableGA[name] {
			dropTypes[name] = true
		}
	}

	for _, tf := range targets {
		pkg := protoreflect.FullName(tf.fdp.GetPackage())
		for _, svc := range tf.fdp.Service {
			svcName := pkg.Append(protoreflect.Name(svc.GetName()))
			kept := make([]*descriptorpb.MethodDescriptorProto, 0, len(svc.Method))
			for _, m := range svc.Method {
				if previewMethods[svcName.Append(protoreflect.Name(m.GetName()))] {
					continue
				}
				kept = append(kept, m)
			}
			svc.Method = kept
		}
		tf.fdp.EnumType = filterEnums(tf.fdp.EnumType, pkg, dropTypes)
		tf.fdp.MessageType = filterMessages(tf.fdp.MessageType, pkg, previewFields, dropTypes)
		// Clear SourceCodeInfo on modified baseline files because deleting
		// declarations invalidates slice indices in Location.Path.
		tf.fdp.SourceCodeInfo = nil
	}

	if _, err := protodesc.NewFiles(out); err != nil {
		return nil, fmt.Errorf("filtered descriptor set is invalid: %w", err)
	}
	return out, nil
}

// hasLegacyPreviewDirective reports whether comment contains a "+ate:preview=<Gate>"
// directive line, as releases before v1.1.0 wrote before preview_gate options existed.
func hasLegacyPreviewDirective(comment string) bool {
	for line := range strings.SplitSeq(comment, "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "+ate:preview="); ok && strings.TrimSpace(after) != "" {
			return true
		}
	}
	return false
}

func visitExtensions(exts protoreflect.ExtensionDescriptors, visit func(protoreflect.FullName)) {
	for i := range exts.Len() {
		visitFieldType(exts.Get(i), visit)
	}
}

func visitMessageExtensions(mds protoreflect.MessageDescriptors, visit func(protoreflect.FullName)) {
	for i := range mds.Len() {
		md := mds.Get(i)
		visitExtensions(md.Extensions(), visit)
		visitMessageExtensions(md.Messages(), visit)
	}
}

func visitFileReferences(fd protoreflect.FileDescriptor, visit func(protoreflect.FullName)) {
	svcs := fd.Services()
	for i := range svcs.Len() {
		methods := svcs.Get(i).Methods()
		for j := range methods.Len() {
			m := methods.Get(j)
			visit(m.Input().FullName())
			visit(m.Output().FullName())
		}
	}
	visitMessageReferences(fd.Messages(), visit)
	visitExtensions(fd.Extensions(), visit)
}

func visitMessageReferences(mds protoreflect.MessageDescriptors, visit func(protoreflect.FullName)) {
	for i := range mds.Len() {
		md := mds.Get(i)
		fields := md.Fields()
		for j := range fields.Len() {
			visitFieldType(fields.Get(j), visit)
		}
		visitExtensions(md.Extensions(), visit)
		visitMessageReferences(md.Messages(), visit)
	}
}

func visitFieldType(f protoreflect.FieldDescriptor, visit func(protoreflect.FullName)) {
	if f.IsMap() {
		visitFieldType(f.MapValue(), visit)
		return
	}
	switch f.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		visit(f.Message().FullName())
	case protoreflect.EnumKind:
		visit(f.Enum().FullName())
	}
}

func filterEnums(enums []*descriptorpb.EnumDescriptorProto, prefix protoreflect.FullName, dropTypes map[protoreflect.FullName]bool) []*descriptorpb.EnumDescriptorProto {
	kept := make([]*descriptorpb.EnumDescriptorProto, 0, len(enums))
	for _, e := range enums {
		if dropTypes[prefix.Append(protoreflect.Name(e.GetName()))] {
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

func filterMessages(msgs []*descriptorpb.DescriptorProto, prefix protoreflect.FullName, previewFields, dropTypes map[protoreflect.FullName]bool) []*descriptorpb.DescriptorProto {
	kept := make([]*descriptorpb.DescriptorProto, 0, len(msgs))
	for _, m := range msgs {
		fullName := prefix.Append(protoreflect.Name(m.GetName()))
		if dropTypes[fullName] {
			continue
		}

		keptFields := make([]*descriptorpb.FieldDescriptorProto, 0, len(m.Field))
		keptFieldTypes := map[string]bool{}
		for _, f := range m.Field {
			if previewFields[fullName.Append(protoreflect.Name(f.GetName()))] {
				continue
			}
			keptFields = append(keptFields, f)
			if tn := strings.TrimPrefix(f.GetTypeName(), "."); tn != "" {
				keptFieldTypes[tn] = true
			}
		}
		m.Field = keptFields
		compactOneofs(m)

		m.EnumType = filterEnums(m.EnumType, fullName, dropTypes)

		// Keep synthetic map entries only when a remaining field uses them;
		// recurse on regular nested messages while preserving declaration order.
		keptNested := make([]*descriptorpb.DescriptorProto, 0, len(m.NestedType))
		for _, nt := range m.NestedType {
			if nt.GetOptions().GetMapEntry() {
				entryName := string(fullName.Append(protoreflect.Name(nt.GetName())))
				if keptFieldTypes[entryName] {
					keptNested = append(keptNested, nt)
				}
				continue
			}
			keptNested = append(keptNested, filterMessages([]*descriptorpb.DescriptorProto{nt}, fullName, previewFields, dropTypes)...)
		}
		m.NestedType = keptNested

		kept = append(kept, m)
	}
	return kept
}

// compactOneofs drops OneofDecls that no remaining field references and remaps
// OneofIndex on the remaining fields.
func compactOneofs(m *descriptorpb.DescriptorProto) {
	if len(m.OneofDecl) == 0 {
		return
	}
	used := make([]bool, len(m.OneofDecl))
	for _, f := range m.Field {
		if f.OneofIndex != nil {
			idx := int(*f.OneofIndex)
			if idx >= 0 && idx < len(used) {
				used[idx] = true
			}
		}
	}
	remap := make([]int32, len(m.OneofDecl))
	kept := make([]*descriptorpb.OneofDescriptorProto, 0, len(m.OneofDecl))
	for i, od := range m.OneofDecl {
		if !used[i] {
			continue
		}
		remap[i] = int32(len(kept))
		kept = append(kept, od)
	}
	m.OneofDecl = kept
	for _, f := range m.Field {
		if f.OneofIndex != nil {
			idx := remap[*f.OneofIndex]
			f.OneofIndex = &idx
		}
	}
}
