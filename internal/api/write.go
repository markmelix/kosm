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
