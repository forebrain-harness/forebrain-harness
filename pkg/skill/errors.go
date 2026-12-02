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

package skill

import "errors"

var (
	// ErrMissingYAMLFrontmatter is returned when a SKILL.md file does not contain YAML frontmatter.
	ErrMissingYAMLFrontmatter = errors.New("missing YAML frontmatter")
	// ErrInvalidSkillFormat is returned when a SKILL.md file has an invalid format.
	ErrInvalidSkillFormat = errors.New("invalid SKILL.md format")
	// ErrMissingDescription is returned when a SKILL.md carries no description.
	// The description is the whole of how a skill reaches the model — the
	// prompt catalog lists name, description and path, and the model decides
	// from the description alone whether a skill applies — so a skill without
	// one is never loaded, listed, or offered anywhere, and creating or
	// installing it would only leave the user a skill that does nothing.
	ErrMissingDescription = errors.New("a skill needs a description in its SKILL.md frontmatter, or it is never loaded")
	// ErrMissingSkillName is returned when a SKILL.md's frontmatter carries no name.
	ErrMissingSkillName = errors.New("a skill needs a name in its SKILL.md frontmatter")
	// ErrInvalidSkillName is returned when the frontmatter name breaks the Agent
	// Skills name rule; the caller wraps it with the offending name.
	ErrInvalidSkillName = errors.New("is not a valid Agent Skills name: use 1-64 lowercase letters, digits and single hyphens, with no hyphen at either end")
	// ErrDescriptionTooLong is returned when the description is over the Agent
	// Skills limit.
	ErrDescriptionTooLong = errors.New("the description is over the Agent Skills limit of 1024 characters; shorten it")
	// ErrCompatibilityTooLong is returned when compatibility is over the Agent
	// Skills limit.
	ErrCompatibilityTooLong = errors.New("compatibility is over the Agent Skills limit of 500 characters; shorten it")
	// ErrGitMissing is returned when a package has to be fetched with git and
	// git is not on PATH.
	ErrGitMissing = errors.New("git is not installed, so skill packages cannot be fetched")
	// ErrNoSkillsInPackage is returned when a fetched package holds no
	// SKILL.md anywhere.
	ErrNoSkillsInPackage = errors.New("the package contains no skill")
	// ErrUnsupportedSource is returned for a reference that is neither a git
	// URL nor an owner/repo pair.
	ErrUnsupportedSource = errors.New("the source must be a git URL or an owner/repo pair")
	// ErrNoUpstreamRevision is the answer when a pull cloned its upstream
	// successfully but could not read the commit it landed on. A version
	// record without a revision cannot answer "has upstream moved?", so the
	// pull fails instead of guessing.
	ErrNoUpstreamRevision = errors.New("could not read the upstream revision")
)
