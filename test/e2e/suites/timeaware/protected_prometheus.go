// Copyright 2026 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package timeaware

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	monitoring "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"golang.org/x/crypto/bcrypt"
	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/cert"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/configurations"
	e2econstant "github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/constant"
	"github.com/kai-scheduler/KAI-scheduler/test/e2e/modules/utils"
	kai "github.com/kai-scheduler/api/kai/v1"
	db "github.com/kai-scheduler/api/usagedb"
)

func configureProtectedPrometheus(ctx context.Context) {
	By("Federating managed usage and capacity metrics through a TLS Prometheus with native basic auth")
	ns := e2econstant.SystemPodsNamespace
	name := "usage-" + utils.GenerateRandomK8sName(8)
	host := name + "." + ns + ".svc"
	c := testCtx.ControllerClient
	create := func(obj client.Object) {
		Expect(c.Create(ctx, obj)).To(Succeed())
		DeferCleanup(func(ctx context.Context) { Expect(client.IgnoreNotFound(c.Delete(ctx, obj))).To(Succeed()) })
	}
	managed := &core.Pod{}
	Expect(c.Get(ctx, client.ObjectKey{Namespace: ns, Name: prometheusPodName}, managed)).To(Succeed())
	var image string
	for _, container := range managed.Spec.Containers {
		if container.Name == "prometheus" {
			image = container.Image
		}
	}
	Expect(image).NotTo(BeEmpty())
	chain, key, err := cert.GenerateSelfSignedCertKey(host, nil, nil)
	Expect(err).NotTo(HaveOccurred())
	_, ca := pem.Decode(chain)
	Expect(ca).NotTo(BeEmpty())
	password := utils.GenerateRandomK8sName(24)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	Expect(err).NotTo(HaveOccurred())
	meta := metav1.ObjectMeta{Name: name, Namespace: ns}
	create(&core.ConfigMap{ObjectMeta: meta, Data: map[string]string{"ca.crt": string(ca)}})
	creds := &core.Secret{ObjectMeta: meta, Data: map[string][]byte{"username": []byte("reader"), "password": []byte(password)}}
	creds.Labels = map[string]string{"kai.scheduler/usage-db-auth": "true"}
	create(creds)
	web := fmt.Sprintf("tls_server_config:\n  cert_file: /config/tls.crt\n  key_file: /config/tls.key\nbasic_auth_users:\n  reader: %s\n", hash)
	scrape := fmt.Sprintf(`scrape_configs:
- job_name: usage
  scrape_interval: 5s
  scrape_timeout: 4s
  honor_labels: true
  metrics_path: /federate
  params:
    'match[]': ['{__name__=~"kai_queue_allocated_.*|kube_node_status_capacity"}']
  static_configs:
  - targets: ['%s:9090']
`, prometheusOperatedServiceName)
	server := &core.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "-server", Namespace: ns}, Data: map[string][]byte{
		"tls.crt": chain, "tls.key": key, "web.yml": []byte(web), "prometheus.yml": []byte(scrape),
	}}
	create(server)
	labels := map[string]string{"app": name}
	create(&core.Service{ObjectMeta: meta, Spec: core.ServiceSpec{Selector: labels, Ports: []core.ServicePort{{Name: "https", Port: 9090}}}})
	pod := &core.Pod{ObjectMeta: meta, Spec: core.PodSpec{
		AutomountServiceAccountToken: ptr.To(false),
		Volumes:                      []core.Volume{{Name: "config", VolumeSource: core.VolumeSource{Secret: &core.SecretVolumeSource{SecretName: server.Name}}}},
		Containers: []core.Container{{
			Name: "prometheus", Image: image,
			Args:         []string{"--web.config.file=/config/web.yml", "--config.file=/config/prometheus.yml", "--storage.tsdb.path=/tmp/data"},
			VolumeMounts: []core.VolumeMount{{Name: "config", MountPath: "/config", ReadOnly: true}},
		}},
	}}
	pod.Labels = labels
	create(pod)
	By("Checking that the fixture rejects a query without credentials")
	Eventually(func() int {
		var code int
		testCtx.KubeClientset.CoreV1().RESTClient().Get().Namespace(ns).Resource("services").Name("https:"+name+":https").SubResource("proxy").Suffix("api/v1/query").Param("query", "up").Do(ctx).StatusCode(&code)
		return code
	}, prometheusReadyTimeout, time.Second).Should(Equal(http.StatusUnauthorized))

	By("Switching the default shard to the protected store")
	shard := &kai.SchedulingShard{}
	Expect(c.Get(ctx, client.ObjectKey{Name: defaultShardName}, shard)).To(Succeed())
	selector := func(key string) core.SecretKeySelector {
		return core.SecretKeySelector{LocalObjectReference: core.LocalObjectReference{Name: name}, Key: key}
	}
	DeferCleanup(func(ctx context.Context) {
		Expect(configurations.PatchSchedulingShard(ctx, testCtx, defaultShardName, func(s *kai.SchedulingShard) { s.Spec.UsageDBConfig = shard.Spec.UsageDBConfig })).To(Succeed())
		waitForAuthRollout(ctx, false)
	})
	Expect(configurations.PatchSchedulingShard(ctx, testCtx, defaultShardName, func(s *kai.SchedulingShard) {
		s.Spec.UsageDBConfig.ConnectionString = "https://" + host + ":9090"
		s.Spec.UsageDBConfig.Auth = &db.Auth{
			BasicAuth: &monitoring.BasicAuth{Username: selector("username"), Password: selector("password")},
			TLS:       &db.TLS{CA: &monitoring.SecretOrConfigMap{ConfigMap: &core.ConfigMapKeySelector{LocalObjectReference: core.LocalObjectReference{Name: name}, Key: "ca.crt"}}},
		}
	})).To(Succeed())
	waitForAuthRollout(ctx, true)
}

func waitForAuthRollout(ctx context.Context, enabled bool) {
	Eventually(func(g Gomega) {
		d := &apps.Deployment{}
		g.Expect(testCtx.ControllerClient.Get(ctx, client.ObjectKey{Namespace: e2econstant.SystemPodsNamespace, Name: e2econstant.SchedulerDeploymentName}, d)).To(Succeed())
		mounted := false
		for _, v := range d.Spec.Template.Spec.Volumes {
			if v.Name == "usage-db-auth" {
				mounted = true
			}
		}
		g.Expect(mounted).To(Equal(enabled))
		g.Expect(d.Status.ObservedGeneration).To(Equal(d.Generation))
		g.Expect(d.Status.UpdatedReplicas).To(Equal(*d.Spec.Replicas))
		g.Expect(d.Status.AvailableReplicas).To(Equal(*d.Spec.Replicas))
	}, prometheusReadyTimeout, time.Second).Should(Succeed())
}
