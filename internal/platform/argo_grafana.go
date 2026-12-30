package platform

import "fmt"

func (g argoGrafana) configure(values map[string]any, host string) {
	values[argoEnabledKey] = true
	values["argocdUrl"] = "https://" + host
	values["secret"] = map[string]any{createKey: false, argoNameKey: g.Secret}
	values["notifiers"] = map[string]string{
		"service.webhook.grafana": fmt.Sprintf(
			"url: %s\nheaders:\n- name: Authorization\n  value: Bearer $grafana-api-key\n"+
				"- name: Content-Type\n  value: application/json\n", g.AnnotationURL),
	}
	values["templates"] = map[string]string{"template.app-deployed": grafanaTemplate}
	values["triggers"] = map[string]string{"trigger.on-deployed": grafanaTrigger}
	values["subscriptions"] = []map[string][]string{
		{"recipients": {"grafana"}, "triggers": {"on-deployed"}},
	}
}

const grafanaTemplate = `message: deployed
webhook:
  grafana:
    method: POST
    body: |
      {"text":"{{.app.metadata.name}} deployed {{.app.status.sync.revision}}` +
	`","tags":["deploy","{{.app.metadata.name}}"]}
`

const grafanaTrigger = "- description: Annotate Grafana once per synced revision after the app is healthy.\n" +
	"  oncePer: app.status.sync.revision\n  send: [app-deployed]\n" +
	"  when: app.status.operationState != nil && app.status.operationState.phase in ['Succeeded'] && " +
	"app.status.health.status == 'Healthy' && app.metadata.name != 'root' && " +
	"time.Now().Sub(time.Parse(app.status.operationState.finishedAt)).Minutes() < 10\n"
