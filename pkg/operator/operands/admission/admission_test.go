// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package admission

import (
	"context"
	"testing"

	"golang.org/x/exp/maps"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/client-go/kubernetes/scheme"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/common/test_utils"
	nvidiav1 "github.com/kai-scheduler/KAI-scheduler/third_party/nvidia/gpu-operator/api/nvidia/v1"
	"github.com/kai-scheduler/api/constants"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	kaiv1admission "github.com/kai-scheduler/api/kai/v1/admission"
	kaiv1common "github.com/kai-scheduler/api/kai/v1/common"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestAdmission(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Admission operand Suite")
}

var _ = Describe("Admission", func() {
	var (
		fakeKubeClient client.Client
		a              *Admission
		kaiConfig      *kaiv1.Config
		ctx            context.Context
	)

	BeforeEach(func() {
		ctx = context.Background()
		testScheme := scheme.Scheme
		utilruntime.Must(kaiv1.AddToScheme(testScheme))
		utilruntime.Must(nvidiav1.AddToScheme(testScheme))

		fakeKubeClient = fake.NewClientBuilder().WithScheme(testScheme).Build()
		a = &Admission{}
		kaiConfig = kaiConfigForAdmission()
	})

	Describe("DesiredState", func() {
		Context("when admission is not enabled", func() {
			It("should return no objects", func() {
				kaiConfig.Spec.Admission.Service.Enabled = ptr.To(false)
				objects, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(objects).To(BeEmpty())
			})
		})

		Context("when admission is enabled", func() {
			var objects []client.Object
			var err error

			BeforeEach(func() {
				objects, err = a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(len(objects)).To(BeNumerically(">", 1))
			})

			It("should use the same secret in deployment and both webhooks", func() {
				secret := getSecret(objects)
				deployment := getDeployment(objects)
				mutatingWebhook := getMutatingWebhook(objects)
				validatingWebhook := getValidatingWebhook(objects)

				Expect(deployment.Spec.Template.Spec.Volumes).To(HaveLen(1))
				Expect(deployment.Spec.Template.Spec.Volumes[0].Secret.SecretName).To(Equal(secret.Name))

				Expect(mutatingWebhook.Webhooks).To(HaveLen(1))
				Expect(mutatingWebhook.Webhooks[0].ClientConfig.CABundle).To(Equal(secret.Data[certKey]))

				// One webhook for pods, one for the Topology one-to-one alias validation,
				// and one for the pods/resize validation.
				Expect(validatingWebhook.Webhooks).To(HaveLen(3))
				for _, wh := range validatingWebhook.Webhooks {
					Expect(wh.ClientConfig.CABundle).To(Equal(secret.Data[certKey]))
					Expect(wh.ClientConfig.Service.Name).To(Equal(defaultResourceName))
				}

				Expect(mutatingWebhook.Webhooks[0].ClientConfig.Service.Name).To(Equal(defaultResourceName))
			})

			It("should preserve existing deployment labels", func() {
				existingDeployment := getDeployment(objects)
				maps.Copy(existingDeployment.Labels, map[string]string{"foo": "bar"})
				maps.Copy(existingDeployment.Spec.Template.Labels, map[string]string{"kai": "scheduler"})
				Expect(fakeKubeClient.Create(ctx, existingDeployment)).To(Succeed())

				updatedObjects, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				updatedDeployment := getDeployment(updatedObjects)
				Expect(updatedDeployment.Labels).To(HaveKeyWithValue("foo", "bar"))
				Expect(updatedDeployment.Spec.Template.Labels).To(HaveKeyWithValue("kai", "scheduler"))
			})

			It("should configure service with correct selector", func() {
				service := getService(objects)
				Expect(service.Spec.Selector).To(HaveKeyWithValue("app", defaultResourceName))
			})

			It("should name webhook configurations from Config fields", func() {
				kaiConfig.Spec.Admission.MutatingWebhookConfigurationName = ptr.To("mutating-custom-admission")
				kaiConfig.Spec.Admission.ValidatingWebhookConfigurationName = ptr.To("validating-custom-admission")

				namedObjects, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				Expect(getMutatingWebhook(namedObjects).Name).To(Equal("mutating-custom-admission"))
				Expect(getValidatingWebhook(namedObjects).Name).To(Equal("validating-custom-admission"))
			})

			It("should preserve labels on webhook configurations owned by this Config", func() {
				mutatingWebhook := getMutatingWebhook(objects)
				maps.Copy(mutatingWebhook.Labels, map[string]string{"foo": "bar"})
				mutatingWebhook.SetOwnerReferences([]metav1.OwnerReference{kaiConfigOwnerRef(kaiConfig)})
				Expect(fakeKubeClient.Create(ctx, mutatingWebhook)).To(Succeed())

				updatedObjects, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(getMutatingWebhook(updatedObjects).Labels).To(HaveKeyWithValue("foo", "bar"))
			})

			It("should adopt webhook configurations owned by a previous Config with the same name", func() {
				mutatingWebhook := getMutatingWebhook(objects)
				previousOwner := kaiConfigOwnerRef(kaiConfig)
				previousOwner.UID = "deleted-config-uid"
				mutatingWebhook.SetOwnerReferences([]metav1.OwnerReference{previousOwner})
				Expect(fakeKubeClient.Create(ctx, mutatingWebhook)).To(Succeed())

				validatingWebhook := getValidatingWebhook(objects)
				validatingWebhook.SetOwnerReferences([]metav1.OwnerReference{previousOwner})
				Expect(fakeKubeClient.Create(ctx, validatingWebhook)).To(Succeed())

				updatedObjects, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(getMutatingWebhook(updatedObjects).Name).To(Equal(mutatingWebhook.Name))
				Expect(getValidatingWebhook(updatedObjects).Name).To(Equal(validatingWebhook.Name))
			})

			It("should not overwrite webhook configurations owned by another application", func() {
				kaiConfig.Spec.Admission.MutatingWebhookConfigurationName = ptr.To("foreign-mutating-webhook")
				Expect(fakeKubeClient.Create(ctx, &admissionv1.MutatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name: "foreign-mutating-webhook",
						OwnerReferences: []metav1.OwnerReference{{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
							Name:       "other-app",
							UID:        "other-uid",
							Controller: ptr.To(true),
						}},
					},
				})).To(Succeed())

				_, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(MatchError(ContainSubstring("already exists and is owned by Deployment/other-app")))
			})

			It("should not overwrite unowned webhook configurations", func() {
				kaiConfig.Spec.Admission.ValidatingWebhookConfigurationName = ptr.To("unowned-validating-webhook")
				Expect(fakeKubeClient.Create(ctx, &admissionv1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{Name: "unowned-validating-webhook"},
				})).To(Succeed())

				_, err := a.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(MatchError(ContainSubstring("already exists and is not owned by KAI Config")))
			})
		})
	})
})

func getDeployment(objects []client.Object) *appsv1.Deployment {
	deploymentT := test_utils.FindTypeInObjects[*appsv1.Deployment](objects)
	Expect(deploymentT).NotTo(BeNil())
	return *deploymentT
}

func getService(objects []client.Object) *v1.Service {
	serviceT := test_utils.FindTypeInObjects[*v1.Service](objects)
	Expect(serviceT).NotTo(BeNil())
	return *serviceT
}

func getMutatingWebhook(objects []client.Object) *admissionv1.MutatingWebhookConfiguration {
	webhookT := test_utils.FindTypeInObjects[*admissionv1.MutatingWebhookConfiguration](objects)
	Expect(webhookT).NotTo(BeNil())
	return *webhookT
}

func getValidatingWebhook(objects []client.Object) *admissionv1.ValidatingWebhookConfiguration {
	webhookT := test_utils.FindTypeInObjects[*admissionv1.ValidatingWebhookConfiguration](objects)
	Expect(webhookT).NotTo(BeNil())
	return *webhookT
}

func getSecret(objects []client.Object) *v1.Secret {
	secretT := test_utils.FindTypeInObjects[*v1.Secret](objects)
	Expect(secretT).NotTo(BeNil())
	return *secretT
}

func kaiConfigOwnerRef(kaiConfig *kaiv1.Config) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: kaiv1.GroupVersion.String(),
		Kind:       "Config",
		Name:       kaiConfig.Name,
		UID:        kaiConfig.UID,
		Controller: ptr.To(true),
	}
}

func kaiConfigForAdmission() *kaiv1.Config {
	kaiConfig := &kaiv1.Config{
		TypeMeta: metav1.TypeMeta{
			APIVersion: kaiv1.GroupVersion.String(),
			Kind:       "Config",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: constants.DefaultKAIConfigSingeltonInstanceName,
			UID:  "kai-config-uid",
		},
	}
	kaiConfig.Spec.SetDefaultsWhereNeeded()
	kaiConfig.Spec.Admission.Service.Enabled = ptr.To(true)
	kaiConfig.Spec.Admission.Replicas = ptr.To(int32(1))
	kaiConfig.Spec.Admission.Service.Resources = &kaiv1common.Resources{
		Requests: v1.ResourceList{
			v1.ResourceCPU:    resource.MustParse("50m"),
			v1.ResourceMemory: resource.MustParse("256Mi"),
		},
		Limits: v1.ResourceList{
			v1.ResourceCPU:    resource.MustParse("100m"),
			v1.ResourceMemory: resource.MustParse("512Mi"),
		},
	}
	kaiConfig.Spec.Admission.Webhook = &kaiv1admission.Webhook{
		Port:        ptr.To(443),
		TargetPort:  ptr.To(9443),
		ProbePort:   ptr.To(8081),
		MetricsPort: ptr.To(8080),
	}
	kaiConfig.Spec.Admission.Service.Image = &kaiv1common.Image{
		Name:       ptr.To("admission"),
		Repository: ptr.To("registry/local/kai-scheduler"),
		Tag:        ptr.To("latest"),
		PullPolicy: ptr.To(v1.PullIfNotPresent),
	}
	kaiConfig.Spec.Global.SchedulerName = ptr.To("kai-scheduler")
	kaiConfig.Spec.Global.QueueLabelKey = ptr.To("kai.scheduler/queue")

	return kaiConfig
}
