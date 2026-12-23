package api

import (
	"regexp"
	"strings"
)

type GitSource struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Directory  string `json:"directory,omitempty"`
}

type GitRequest struct {
	GitSource

	Branch string `json:"branch"`
}

type ReleaseRecord struct {
	ID    int64  `json:"id"`
	Phase string `json:"phase"`
	Spec  Spec   `json:"spec"`
	At    string `json:"at"`
}

type RollbackRequest struct {
	ReleaseID       int64  `json:"releaseId,omitempty"`
	Commit          string `json:"commit,omitempty"`
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

var (
	repositoryPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
	commitPattern     = regexp.MustCompile(`^[a-f0-9]{40}$`)
	branchPattern     = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]{0,254}$`)
)

func ValidRepository(repository string) bool {
	_, name, _ := strings.Cut(repository, "/")

	return repositoryPattern.MatchString(repository) && name != "." && name != ".."
}

func ValidCommit(commit string) bool {
	return commitPattern.MatchString(commit)
}

func ValidBranch(branch string) bool {
	return branchPattern.MatchString(branch) && !strings.Contains(branch, "..") &&
		!strings.Contains(branch, "//") && !strings.HasSuffix(branch, "/")
}

func RollbackSpec(target, current Spec) Spec {
	target.Domain = current.Domain
	target.PostgresPaused = target.PostgresPaused ||
		(target.Postgres == "" && current.Postgres != "")
	target.Postgres = current.Postgres
	target.Retention = current.Retention

	return target
}
