package api

type DesiredService struct {
	APIVersion string          `json:"apiVersion"`
	Kind       string          `json:"kind"`
	Metadata   ReleaseMetadata `json:"metadata"`
	Spec       Spec            `json:"spec"`
}

type ReleaseMetadata struct {
	Name            string `json:"name"`
	ResourceVersion string `json:"resourceVersion,omitempty"`
}

func NewDesiredService(name string, release ReleaseRequest) DesiredService {
	return DesiredService{
		APIVersion: Version,
		Kind:       Kind,
		Metadata:   ReleaseMetadata{Name: name, ResourceVersion: release.ResourceVersion},
		Spec:       release.Spec,
	}
}

type StatusPatch struct {
	Metadata VersionPrecondition `json:"metadata"`
	Status   Status              `json:"status"`
}

type VersionPrecondition struct {
	ResourceVersion string `json:"resourceVersion"`
}

func NewStatusPatch(resourceVersion string, status Status) StatusPatch {
	return StatusPatch{
		Metadata: VersionPrecondition{ResourceVersion: resourceVersion},
		Status:   status,
	}
}

type FinalizersPatch struct {
	Metadata FinalizerMetadata `json:"metadata"`
}

type FinalizerMetadata struct {
	ResourceVersion string   `json:"resourceVersion"`
	Finalizers      []string `json:"finalizers"`
}

func NewFinalizersPatch(resourceVersion string, finalizers []string) FinalizersPatch {
	return FinalizersPatch{Metadata: FinalizerMetadata{
		ResourceVersion: resourceVersion,
		Finalizers:      finalizers,
	}}
}

type ReleasePatch struct {
	Metadata VersionPrecondition `json:"metadata"`
	Spec     ReleaseSpecPatch    `json:"spec"`
}

type ReleaseSpecPatch struct {
	PrivateSource    bool                `json:"privateSource"`
	Source           *releaseSourcePatch `json:"source"`
	Actor            *string             `json:"actor"`
	DomainRetirement DomainRetirement    `json:"domainRetirement,omitzero"`
	Image            string              `json:"image"`
	Port             int                 `json:"port"`
	Domain           *string             `json:"domain"`
	Postgres         *string             `json:"postgres"`
	Retention        *string             `json:"retention"`
	PostgresPaused   bool                `json:"postgresPaused"`
}

func NewReleasePatch(version string, spec Spec) ReleasePatch {
	return ReleasePatch{
		Metadata: VersionPrecondition{ResourceVersion: version},
		Spec: ReleaseSpecPatch{
			DomainRetirement: spec.DomainRetirement,
			Source:           releaseSource(spec.Source),
			PrivateSource:    spec.PrivateSource,
			Actor:            optionalString(spec.Actor),
			Image:            spec.Image,
			Port:             spec.Port,
			Domain:           optionalString(spec.Domain),
			Postgres:         optionalString(spec.Postgres),
			Retention:        optionalString(spec.Retention),
			PostgresPaused:   spec.PostgresPaused,
		},
	}
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}

type releaseSourcePatch struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Directory  string `json:"directory"`
}

func releaseSource(source GitSource) *releaseSourcePatch {
	if source == (GitSource{}) {
		return nil
	}

	return &releaseSourcePatch{
		Repository: source.Repository, Commit: source.Commit, Directory: source.Directory,
	}
}
