package prebuild

import (
	"testing"
)

// testDigest is a digest of no image.
const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// TestParseRef is each kind of image reference, as its host and path and its rest:
// Docker Hub's short names written out, the host in lower case and without port 443, the
// tag or the digest kept; none for a reference with a variable in its name.
func TestParseRef(t *testing.T) {
	for ref, want := range map[string]string{
		"debian":                                 "docker.io/library/debian",
		"debian:12":                              "docker.io/library/debian:12",
		"library/debian:12":                      "docker.io/library/debian:12",
		"docker.io/debian:12":                    "docker.io/library/debian:12",
		"index.docker.io/library/debian:12":      "docker.io/library/debian:12",
		"bitnami/redis:7":                        "docker.io/bitnami/redis:7",
		"alpine:3.20@" + testDigest:              "docker.io/library/alpine:3.20@" + testDigest,
		"mcr.microsoft.com/devcontainers/base:1": "mcr.microsoft.com/devcontainers/base:1",
		"QUAY.IO/acme/tool:1":                    "quay.io/acme/tool:1",
		"ghcr.io:443/acme/x:1":                   "ghcr.io/acme/x:1",
		"mcr.microsoft.com/python:1-${VARIANT}":  "mcr.microsoft.com/python:1-${VARIANT}",
		"registry.example.com/shared/factory:1":  "registry.example.com/shared/factory:1",
		"localhost:5000/shop":                    "localhost:5000/shop",
		"localhost/shop":                         "localhost/shop",
		// With a variable in the name, or no name.
		"${IMAGE}":        "",
		"$IMAGE:1":        "",
		"debian${X}":      "",
		"ghcr.io/${O}/x":  "",
		"docker.io/a${B}": "",
		"":                "",
	} {
		r, ok := parseRef(ref)
		got := ""
		if ok {
			got = r.name() + r.rest
		}
		if got != want || ok != (want != "") {
			t.Errorf("parseRef(%q) = %q, %v, want %q", ref, got, ok, want)
		}
	}
}

// TestDockerfileBase is the image each build starts from: the last stage's or
// build.target's, through the stages it starts from, with the ARGs before the first FROM
// and the build arguments, and the --platform of its FROM; none for scratch, a
// --platform with a variable and a variable with no value. A FROM in a here-document's
// body is not a stage, and a line goes on past the escape character the escape directive
// sets.
func TestDockerfileBase(t *testing.T) {
	const stages = "ARG V=11\nARG W\nFROM debian:${V} AS base\nFROM base AS dev\nFROM alpine:3 AS other\nFROM dev\n"
	cases := []struct {
		name, data, target string
		args               map[string]string
		want, platform     string
	}{
		{name: "last stage through two", data: stages, want: "debian:11"},
		{name: "a build argument", data: stages, args: map[string]string{"V": "12"}, want: "debian:12"},
		{name: "build.target", data: stages, target: "OTHER", want: "alpine:3"},
		{name: "one stage", data: "FROM mcr.microsoft.com/devcontainers/base:1\nRUN true\n", want: "mcr.microsoft.com/devcontainers/base:1"},
		{name: "a default", data: "FROM debian:${V:-bookworm}\n", want: "debian:bookworm"},
		{name: "a default for an empty value", data: "ARG V=\nFROM debian:${V:-bookworm}\n", want: "debian:bookworm"},
		{name: "a default for an unset value only", data: "ARG V=\nFROM debian${V-:x}\n", want: "debian"},
		{name: "an alternative", data: "ARG S=1\nFROM debian${S:+:12}\n", want: "debian:12"},
		{name: "a quoted value", data: "ARG V=\"12\"\nFROM debian:$V\n", want: "debian:12"},
		{name: "an ARG after the first FROM", data: "FROM alpine AS a\nARG V=12\nFROM debian:${V}\n"},
		{name: "a variable with no value", data: "ARG W\nFROM debian:${W}\n"},
		{name: "a variable not declared", data: "FROM debian:$V\n"},
		{name: "a default with a variable", data: "FROM debian:${V:-${W}}\n"},
		{name: "another form", data: "ARG V=12\nFROM debian:${V#1}\n"},
		{name: "scratch", data: "FROM scratch\n"},
		{name: "scratch through a stage", data: "FROM scratch AS s\nFROM s\n"},
		{name: "platform", data: "FROM --platform=linux/amd64 ubuntu:22.04\n", want: "ubuntu:22.04", platform: "linux/amd64"},
		{name: "the build's platform", data: "FROM --platform=$BUILDPLATFORM ubuntu:22.04\n", want: "ubuntu:22.04", platform: "linux/arm64"},
		{name: "the target's platform", data: "FROM --platform=${TARGETPLATFORM} ubuntu:22.04\n", want: "ubuntu:22.04", platform: "linux/arm64"},
		{name: "the target's platform set by an ARG", data: "ARG TARGETPLATFORM=linux/amd64\nFROM --platform=${TARGETPLATFORM} ubuntu:22.04\n"},
		{name: "the build's platform set by a build argument", data: "FROM --platform=$BUILDPLATFORM ubuntu:22.04\n", args: map[string]string{"BUILDPLATFORM": "linux/amd64"}},
		{name: "the build's architecture in the name", data: "FROM example.com/base-${TARGETARCH}:1\n", want: "example.com/base-arm64:1"},
		{name: "platform from an ARG", data: "ARG P=linux/amd64\nFROM --platform=$P ubuntu:22.04\n", want: "ubuntu:22.04", platform: "linux/amd64"},
		{name: "platform with a variable with no value", data: "FROM --platform=$P ubuntu:22.04\n"},
		{name: "a stage named as its image", data: "FROM golang AS golang\nRUN true\n", want: "golang"},
		{name: "a stage named as its image, then the stage", data: "FROM golang:1.23 AS golang\nFROM golang\n", want: "golang:1.23"},
		{name: "a word continued on the next line", data: "FROM ubu\\\nntu:22.04\n", want: "ubuntu:22.04"},
		{name: "a comment inside an instruction", data: "FROM \\\n  # a comment\n  quay.io/acme/tool@" + testDigest + " AS tool\n", want: "quay.io/acme/tool@" + testDigest},
		{name: "a here-document's body", data: "FROM debian:12\nRUN <<EOF\nFROM inside-a-heredoc:1\nEOF\n", want: "debian:12"},
		{name: "a quoted here-document with tabs stripped", data: "FROM debian:12\nRUN <<-'END' sh\n\tFROM inside-another:1\n\tEND\n", want: "debian:12"},
		{name: "a here-document on a file descriptor", data: "FROM debian:12\nRUN 3<<EOF cat <&3\nFROM inside:1\nEOF\n", want: "debian:12"},
		{name: "a here-string and a shift", data: "FROM alpine:3 AS a\nRUN cat <<<\"hello\"\nRUN echo $((1<<4))\nFROM debian:12\n", want: "debian:12"},
		{name: "the escape directive, a line that ends with \\", data: "# escape=`\nFROM `\n  debian:12 AS a\nRUN dir c:\\\nFROM alpine:3\n", want: "alpine:3"},
		{name: "the escape directive, a line that ends with the backtick", data: "# escape=`\nFROM `\n  debian:12 AS a\nRUN dir c:\\\nFROM alpine:3\n", target: "a", want: "debian:12"},
		{name: "no stage", data: "RUN true\n"},
		{name: "an unknown target", data: stages, target: "missing"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, platform, ok := dockerfileBase([]byte(c.data), c.target, c.args, "linux/arm64")
			if got != c.want || platform != c.platform || ok != (c.want != "") {
				t.Errorf("dockerfileBase = %q, %q, %v, want %q, %q", got, platform, ok, c.want, c.platform)
			}
		})
	}
}

// TestPinnedRef is a reference by digest, with a tag or none, as name@digest, and no
// other.
func TestPinnedRef(t *testing.T) {
	for ref, want := range map[string]string{
		"alpine:3.20@" + testDigest:              "alpine@" + testDigest,
		"localhost:5000/x@" + testDigest:         "localhost:5000/x@" + testDigest,
		"alpine:3.20":                            "",
		"alpine@sha256:0123":                     "",
		"registry.example.com/env@" + testDigest: "registry.example.com/env@" + testDigest,
	} {
		got, ok := pinnedRef(ref)
		if got != want || ok != (want != "") {
			t.Errorf("pinnedRef(%q) = %q, %v, want %q", ref, got, ok, want)
		}
	}
}
