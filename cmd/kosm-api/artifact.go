package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/markmelix/kosm/internal/api"
)

const buildResource = "kosmbuilds"

var errInvalidArtifact = errors.New("stored build does not match the requested source")

type buildArtifact struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   api.Metadata      `json:"metadata"`
	Spec       buildArtifactSpec `json:"spec"`
}

type buildArtifactSpec struct {
	Source  api.GitSource `json:"source"`
	Service string        `json:"service"`
	Image   string        `json:"image"`
}

func (s server) sourceImage(
	ctx context.Context,
	dir, name string,
	source api.GitSource,
	output io.Writer,
) (string, error) {
	artifact, err := s.lookupArtifact(ctx, name, source)
	if err == nil {
		return artifact.Spec.Image, nil
	}

	if !missingDomain(err) {
		return "", err
	}

	image, err := s.buildImage(ctx, dir, name, output)
	if err != nil {
		return "", err
	}

	return s.recordArtifact(ctx, name, source, image)
}

func (s server) lookupArtifact(
	ctx context.Context,
	name string,
	source api.GitSource,
) (buildArtifact, error) {
	var artifact buildArtifact
	key, err := artifactKey(name, source)
	if err != nil {
		return artifact, err
	}

	err = s.client.DoContext(ctx, http.MethodGet, s.artifactsPath()+"/"+key, "", nil, &artifact)
	if err != nil {
		return artifact, fmt.Errorf("read build record: %w", err)
	}

	if artifact.Spec.Source != source || artifact.Spec.Service != name ||
		!api.ValidImage(artifact.Spec.Image, s.registry, name) {
		return artifact, errInvalidArtifact
	}

	return artifact, nil
}

func (s server) recordArtifact(
	ctx context.Context,
	name string,
	source api.GitSource,
	image string,
) (string, error) {
	key, err := artifactKey(name, source)
	if err != nil {
		return "", err
	}

	artifact := buildArtifact{
		APIVersion: api.Version, Kind: "KosmBuild", Metadata: api.Metadata{
			Name:              key,
			UID:               "",
			Generation:        0,
			ResourceVersion:   "",
			Finalizers:        nil,
			DeletionTimestamp: nil,
		},
		Spec: buildArtifactSpec{Source: source, Service: name, Image: image},
	}
	err = s.client.DoContext(
		ctx,
		http.MethodPost,
		s.artifactsPath(),
		"application/json",
		artifact,
		nil,
	)
	if conflictingDomain(err) {
		existing, lookupErr := s.lookupArtifact(ctx, name, source)

		return existing.Spec.Image, lookupErr
	}

	if err != nil {
		return "", fmt.Errorf("record build: %w", err)
	}

	return image, nil
}

func (s server) artifactsPath() string {
	return "/apis/" + api.Version + "/namespaces/" + s.namespace + "/" + buildResource
}

func artifactKey(name string, source api.GitSource) (string, error) {
	key, err := json.Marshal(buildArtifactSpec{Source: source, Service: name, Image: ""})
	if err != nil {
		return "", fmt.Errorf("encode build key: %w", err)
	}

	hash := sha256.Sum256(key)

	return "build-" + hex.EncodeToString(hash[:]), nil
}
