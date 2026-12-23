package main

import (
	"fmt"
	"net/http"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/postgres"
)

const (
	portKey       = "port"
	httpPort      = "http"
	pathKey       = "path"
	secretNameKey = "secretName"
)

type condition struct {
	Type    string
	Status  string
	Reason  string
	Message string
}

type deploymentState struct {
	Metadata api.Metadata
	Status   struct {
		ObservedGeneration int64
		Replicas           int
		UpdatedReplicas    int
		AvailableReplicas  int
		Conditions         []condition
	}
}

func (c controller) apply(
	path, name string,
	service api.Service,
	resource object,
	result any,
) error {
	resource["metadata"].(object)["name"] = name
	resource["metadata"].(object)["namespace"] = c.namespace
	resource["metadata"].(object)["ownerReferences"] = []object{{
		"apiVersion": api.Version,
		"kind":       api.Kind,
		"name":       service.Metadata.Name,
		"uid":        service.Metadata.UID,
		"controller": true,
	}}

	err := c.client.Do(
		http.MethodPatch,
		path+"/"+name+"?fieldManager=kosm-controller",
		"application/apply-patch+yaml",
		resource,
		result,
	)
	if err != nil {
		return fmt.Errorf("apply %s: %w", name, err)
	}

	return nil
}

func (c controller) deployment(service api.Service) object {
	labels := object{api.OwnerLabel: service.Metadata.UID}
	container := appContainer(service.Spec)
	pod := appPod(container)

	if service.Spec.Postgres != "" && !service.Spec.PostgresPaused {
		attachPostgres(container, pod, c.postgres.SecretName(service))
	}

	if c.pullSecret != "" {
		pod["imagePullSecrets"] = []object{{"name": c.pullSecret}}
	}

	return object{
		"apiVersion": "apps/v1",
		"kind":       "Deployment",
		"metadata":   object{"labels": labels},
		"spec": object{
			"replicas":                1,
			"progressDeadlineSeconds": 180,
			"strategy": object{
				"type":          "RollingUpdate",
				"rollingUpdate": object{"maxSurge": 1, "maxUnavailable": 0},
			},
			"selector": object{"matchLabels": labels},
			"template": object{
				"metadata": object{"labels": labels},
				"spec":     pod,
			},
		},
	}
}

func appContainer(spec api.Spec) object {
	return object{
		"name":           "app",
		"image":          spec.Image,
		"ports":          []object{{"name": httpPort, "containerPort": spec.Port}},
		"readinessProbe": object{"httpGet": object{pathKey: "/", portKey: httpPort}},
		"securityContext": object{
			"allowPrivilegeEscalation": false,
			"capabilities":             object{"drop": []string{"ALL"}},
		},
		"resources": object{
			"requests": object{"cpu": "25m", "memory": "32Mi"},
			"limits":   object{"memory": "128Mi"},
		},
	}
}

func appPod(container object) object {
	return object{
		"automountServiceAccountToken": false,
		"securityContext": object{
			"runAsNonRoot":   true,
			"seccompProfile": object{"type": "RuntimeDefault"},
		},
		"containers": []object{container},
	}
}

func attachPostgres(container, pod object, secret string) {
	container["env"] = []object{
		{
			"name":      postgres.DSNKey,
			"valueFrom": object{"secretKeyRef": object{"name": secret, "key": postgres.DSNKey}},
		},
	}
	container["volumeMounts"] = []object{
		{"name": "pg-ca", "mountPath": "/var/run/kosm/postgres", "readOnly": true},
	}
	pod["volumes"] = []object{
		{
			"name": "pg-ca",
			"secret": object{
				secretNameKey: secret,
				"items":       []object{{"key": "ca.crt", pathKey: "ca.crt"}},
			},
		},
	}
}

func serviceObject(service api.Service) object {
	labels := object{api.OwnerLabel: service.Metadata.UID}

	return object{
		"apiVersion": "v1",
		"kind":       "Service",
		"metadata":   object{"labels": labels},
		"spec": object{
			"selector": labels,
			"ports":    []object{{"name": "http", "port": 80, "targetPort": "http"}},
		},
	}
}

func (c controller) ingress(name, host string) object {
	return c.ingressForHost(name, host, c.certificateName(name), c.wildcardCertificate == "")
}

func (c controller) ingressForHost(name, host, certificate string, issueCertificate bool) object {
	metadata := object{}
	spec := object{
		"ingressClassName": c.ingressClass,
		"rules": []object{{
			"host": host,
			"http": object{"paths": []object{{
				"path":     "/",
				"pathType": "Prefix",
				"backend":  object{"service": object{"name": name, "port": object{"number": 80}}},
			}}},
		}},
	}
	if certificate != "" {
		if issueCertificate {
			metadata["annotations"] = object{"cert-manager.io/cluster-issuer": c.issuer}
		}

		spec["tls"] = []object{{"hosts": []string{host}, secretNameKey: certificate}}
	}

	return object{
		"apiVersion": "networking.k8s.io/v1",
		"kind":       "Ingress",
		"metadata":   metadata,
		"spec":       spec,
	}
}

func (c controller) certificateName(name string) string {
	if c.wildcardCertificate != "" {
		return c.wildcardCertificate
	}

	if c.issuer != "" {
		return name + "-tls"
	}

	return ""
}

func (c controller) customIngress(name, route, domain string) object {
	return c.ingressForHost(name, domain, route+"-tls", true)
}
