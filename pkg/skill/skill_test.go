// Copyright 2026 Simone Vellei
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

package skill_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
)

func TestParse_ValidSkill(t *testing.T) {
	skillMD := `---
name: pdf-processing
description: Extract text and tables from PDF files, fill forms, merge documents.
license: Apache-2.0
compatibility: Linux, macOS
metadata:
  author: example-org
  version: "1.0"
allowed-tools: pdftk pdftotext
---
BODY`

	s, err := skill.Parse(strings.NewReader(skillMD))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.Name != "pdf-processing" {
		t.Fatalf("Name: expected %q, got %q", "pdf-processing", s.Name)
	}
	if s.Description == "" {
		t.Fatalf("Description: expected non-empty")
	}
	if s.License != "Apache-2.0" {
		t.Fatalf("License: expected %q, got %q", "Apache-2.0", s.License)
	}
	if s.Compatibility != "Linux, macOS" {
		t.Fatalf("Compatibility: expected %q, got %q", "Linux, macOS", s.Compatibility)
	}
	if s.AllowedTools == nil || len(s.AllowedTools) != 2 || s.AllowedTools[0] != "pdftk" || s.AllowedTools[1] != "pdftotext" {
		t.Fatalf("AllowedTools: expected [pdftk pdftotext], got %#v", s.AllowedTools)
	}
	if s.Metadata == nil || s.Metadata["author"] != "example-org" {
		t.Fatalf("Metadata.author: expected %q, got %#v", "example-org", s.Metadata)
	}
	if strings.TrimSpace(s.Body) != "BODY" {
		t.Fatalf("Body: expected %q, got %q", "BODY", s.Body)
	}
}

func TestParse_MissingFrontmatter(t *testing.T) {
	_, err := skill.Parse(strings.NewReader("name: x\ndescription: y\n"))
	if !errors.Is(err, skill.ErrMissingYAMLFrontmatter) {
		t.Fatalf("expected ErrMissingYAMLFrontmatter, got: %v", err)
	}
}

func TestParse_InvalidFormat(t *testing.T) {
	_, err := skill.Parse(strings.NewReader("---\nname: x\n"))
	if !errors.Is(err, skill.ErrInvalidSkillFormat) {
		t.Fatalf("expected ErrInvalidSkillFormat, got: %v", err)
	}
}

// The ecosystem spells allowed-tools two ways, and a skill must parse under
// both: forebrain's own comma-separated string and the YAML list of tool names
// that Claude Code skills ship. The list spelling used to fail the whole
// frontmatter, which dropped the skill from every surface that reads a
// SKILL.md.
func TestParse_AllowedToolsListSpelling(t *testing.T) {
	skillMD := `---
name: humanizer-zh
description: 去除文本中的 AI 生成痕迹。
allowed-tools:
  - Read
  - Write
  - Edit
metadata:
  trigger: 编辑或审阅文本
---
BODY`

	s, err := skill.Parse(strings.NewReader(skillMD))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.Name != "humanizer-zh" {
		t.Fatalf("Name: expected %q, got %q", "humanizer-zh", s.Name)
	}
	if s.Description == "" {
		t.Fatalf("Description: expected non-empty")
	}
	if s.AllowedTools == nil || len(s.AllowedTools) != 3 || s.AllowedTools[0] != "Read" || s.AllowedTools[1] != "Write" || s.AllowedTools[2] != "Edit" {
		t.Fatalf("AllowedTools: expected [Read Write Edit], got %#v", s.AllowedTools)
	}
	if s.Metadata["trigger"] != "编辑或审阅文本" {
		t.Fatalf("Metadata.trigger: expected %q, got %#v", "编辑或审阅文本", s.Metadata)
	}
	if strings.TrimSpace(s.Body) != "BODY" {
		t.Fatalf("Body: expected %q, got %q", "BODY", s.Body)
	}
}

// The ecosystem spells the two control keys differently: Claude Code and the
// other Agent Skills clients write user-invocable and disable-model-invocation
// where forebrain writes slash-command and model-invocation. A skill authored
// for another client must carry the meaning its author declared instead of
// silently ignoring the key, and forebrain's own spelling wins when a file
// carries both. Absent keys stay nil: nil is the permissive default, not a
// materialized yes.
func TestParse_EcosystemFlagAliases(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }
	cases := []struct {
		name        string
		frontmatter string
		wantSlash   *bool
		wantModel   *bool
	}{
		{
			name:        "disable-model-invocation true",
			frontmatter: "name: x\ndescription: y\ndisable-model-invocation: true",
			wantModel:   boolPtr(false),
		},
		{
			name:        "disable-model-invocation false",
			frontmatter: "name: x\ndescription: y\ndisable-model-invocation: false",
			wantModel:   boolPtr(true),
		},
		{
			name:        "user-invocable false",
			frontmatter: "name: x\ndescription: y\nuser-invocable: false",
			wantSlash:   boolPtr(false),
		},
		{
			name:        "forebrain spelling wins when both disagree",
			frontmatter: "name: x\ndescription: y\nslash-command: true\nuser-invocable: false\nmodel-invocation: false\ndisable-model-invocation: true",
			wantSlash:   boolPtr(true),
			wantModel:   boolPtr(false),
		},
		{
			name:        "neither key leaves the permissive default",
			frontmatter: "name: x\ndescription: y",
			wantSlash:   nil,
			wantModel:   nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := skill.Parse(strings.NewReader("---\n" + tc.frontmatter + "\n---\nBODY"))
			if err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			if !sameBoolPtr(s.SlashCommand, tc.wantSlash) {
				t.Fatalf("SlashCommand: expected %s, got %s", describeBoolPtr(tc.wantSlash), describeBoolPtr(s.SlashCommand))
			}
			if !sameBoolPtr(s.ModelInvocation, tc.wantModel) {
				t.Fatalf("ModelInvocation: expected %s, got %s", describeBoolPtr(tc.wantModel), describeBoolPtr(s.ModelInvocation))
			}
		})
	}
}

func sameBoolPtr(got, want *bool) bool {
	if got == nil || want == nil {
		return got == want
	}
	return *got == *want
}

func describeBoolPtr(v *bool) string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("%t", *v)
}

// The official client guide names an unquoted ": " in a value as the most
// common malformed-YAML case in skills authored for other clients, and asks
// clients to retry with the value quoted or folded. Forebrain used to drop the
// whole skill on the first decode failure, with no trace.
func TestParse_RepairsAnUnquotedColonValue(t *testing.T) {
	skillMD := `---
name: pdf-processing
description: Use this skill when: the user asks about PDFs
---
body`

	s, err := skill.Parse(strings.NewReader(skillMD))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.Name != "pdf-processing" {
		t.Fatalf("Name: expected %q, got %q", "pdf-processing", s.Name)
	}
	if s.Description != "Use this skill when: the user asks about PDFs" {
		t.Fatalf("Description: expected %q, got %q", "Use this skill when: the user asks about PDFs", s.Description)
	}
}

// The repair is a retry, not a rewrite of every document: a document that is
// broken for another reason must still fail, and the error the caller sees is
// the original decode error.
func TestParse_RepairLeavesBrokenDocumentsBroken(t *testing.T) {
	cases := []struct {
		name string
		doc  string
	}{
		{
			name: "unclosed flow sequence",
			doc:  "---\nname: x\ndescription: [unclosed\n---\nBODY",
		},
		{
			name: "tab-indented value",
			doc:  "---\nname: x\ndescription:\n\ttabbed\n---\nBODY",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := skill.Parse(strings.NewReader(tc.doc)); err == nil {
				t.Fatalf("expected the broken document to still fail, got no error")
			}
		})
	}
}

// The repair only rewrites top-level key lines. A quoted value is left to the
// decoder, a nested line is never touched (so a nested malformed value stays
// malformed), and a top-level repair does not swallow the keys below it.
func TestParse_RepairTouchesOnlyTopLevelValues(t *testing.T) {
	t.Run("quoted value decodes on the first attempt", func(t *testing.T) {
		s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: \"Use this: when asked\"\n---\nBODY"))
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if s.Description != "Use this: when asked" {
			t.Fatalf("Description: expected %q, got %q", "Use this: when asked", s.Description)
		}
	})
	t.Run("nested malformed value is not repaired", func(t *testing.T) {
		doc := "---\nname: x\ndescription: y\nmetadata:\n  note: a: b\n---\nBODY"
		if _, err := skill.Parse(strings.NewReader(doc)); err == nil {
			t.Fatalf("expected the nested malformed value to still fail, got no error")
		}
	})
	t.Run("repaired top-level value leaves nested keys alone", func(t *testing.T) {
		doc := "---\nname: x\ndescription: Use when: asked\nmetadata:\n  note: \"keep: me\"\n---\nBODY"
		s, err := skill.Parse(strings.NewReader(doc))
		if err != nil {
			t.Fatalf("expected no error, got: %v", err)
		}
		if s.Description != "Use when: asked" {
			t.Fatalf("Description: expected %q, got %q", "Use when: asked", s.Description)
		}
		if s.Metadata["note"] != "keep: me" {
			t.Fatalf("Metadata.note: expected %q, got %#v", "keep: me", s.Metadata["note"])
		}
	})
}

func TestParse_AllowedToolsAbsentStaysEmpty(t *testing.T) {
	s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: y\n---\nBODY"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if len(s.AllowedTools) != 0 {
		t.Fatalf("AllowedTools: expected empty, got %#v", s.AllowedTools)
	}
}

// TestParse_ModelInvocationFalseIsAnExplicitNo pins the pointer: the key
// present and false must be distinguishable from the key absent, because absent
// is what keeps every skill already installed behaving exactly as before.
func TestParse_ModelInvocationFalseIsAnExplicitNo(t *testing.T) {
	s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: y\nmodel-invocation: false\n---\nBODY"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.ModelInvocation == nil || *s.ModelInvocation {
		t.Fatalf("ModelInvocation: expected a non-nil false, got %#v", s.ModelInvocation)
	}
}

// TestParse_ModelInvocationTrueIsAnExplicitYes covers the other spelling: the
// key may be written out, and it must mean the ordinary behavior.
func TestParse_ModelInvocationTrueIsAnExplicitYes(t *testing.T) {
	s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: y\nmodel-invocation: true\n---\nBODY"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.ModelInvocation == nil || !*s.ModelInvocation {
		t.Fatalf("ModelInvocation: expected a non-nil true, got %#v", s.ModelInvocation)
	}
}

func TestParse_ModelInvocationAbsentStaysNil(t *testing.T) {
	s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: y\n---\nBODY"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.ModelInvocation != nil {
		t.Fatalf("ModelInvocation: expected nil, got %#v", s.ModelInvocation)
	}
}

// TestParse_ModelInvocationAndSlashCommandAreIndependent pins that the two keys
// are two axes, not one: a skill can hide its catalog entry and its slash
// command at the same time, and each must survive the other.
func TestParse_ModelInvocationAndSlashCommandAreIndependent(t *testing.T) {
	s, err := skill.Parse(strings.NewReader("---\nname: x\ndescription: y\nslash-command: false\nmodel-invocation: false\n---\nBODY"))
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if s.SlashCommand == nil || *s.SlashCommand {
		t.Fatalf("SlashCommand: expected a non-nil false, got %#v", s.SlashCommand)
	}
	if s.ModelInvocation == nil || *s.ModelInvocation {
		t.Fatalf("ModelInvocation: expected a non-nil false, got %#v", s.ModelInvocation)
	}
}
