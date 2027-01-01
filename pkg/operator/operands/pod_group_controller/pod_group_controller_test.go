// Copyright 2025 NVIDIA CORPORATION
// SPDX-License-Identifier: Apache-2.0

package pod_group_controller

import (
	"context"
	"testing"

	"golang.org/x/exp/maps"
	v1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	generate "github.com/kai-scheduler/KAI-scheduler/pkg/operator/cert-utils"
	"github.com/kai-scheduler/KAI-scheduler/pkg/operator/operands/common/test_utils"
	"github.com/kai-scheduler/api/constants"
	kaiv1 "github.com/kai-scheduler/api/kai/v1"
	"github.com/kai-scheduler/api/kai/v1/common"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestPodGrouper(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "PodGrouper operand Suite")
}

var _ = Describe("PodGrouper", func() {
	Describe("DesiredState", func() {
		var (
			fakeKubeClient client.Client
			pg             *PodGroupController
			kaiConfig      *kaiv1.Config
		)
		BeforeEach(func(ctx context.Context) {
			fakeKubeClient = fake.NewFakeClient()
			pg = &PodGroupController{}
			kaiConfig = kaiConfigForPodGrouper()
		})

		Context("Deployment", func() {
			It("should return a Deployment in the objects list", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(len(objects)).To(BeNumerically(">", 1))

				deploymentT := test_utils.FindTypeInObjects[*appsv1.Deployment](objects)
				Expect(deploymentT).NotTo(BeNil())
				deployment := *deploymentT
				Expect(deployment).NotTo(BeNil())
				Expect(deployment.Name).To(Equal(defaultResourceName))
				Expect(deployment.Spec.Template.Spec.Containers[0].Args).To(ContainElements(
					"--qps", "20", "--burst", "100",
				))
			})

			It("the deployment should keep labels from existing deployment", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				deploymentT := test_utils.FindTypeInObjects[*appsv1.Deployment](objects)
				Expect(deploymentT).NotTo(BeNil())
				deployment := *deploymentT
				maps.Copy(deployment.Labels, map[string]string{
					"foo": "bar",
				})
				maps.Copy(deployment.Spec.Template.Labels, map[string]string{
					"kai": "scheduler",
				})
				Expect(fakeKubeClient.Create(ctx, deployment)).To(Succeed())

				objects, err = pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				deploymentT = test_utils.FindTypeInObjects[*appsv1.Deployment](objects)
				Expect(deploymentT).NotTo(BeNil())
				deployment = *deploymentT
				Expect(deployment.Labels).To(HaveKeyWithValue("foo", "bar"))
				Expect(deployment.Spec.Template.Labels).To(HaveKeyWithValue("kai", "scheduler"))
			})
		})

		Context("Validation Webhooks", func() {
			It("should return validating webhooks in the objects list", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(len(objects)).To(BeNumerically(">", 1))

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(Equal(len(constants.PodGroupValidatedVersions())))
				Expect(validatingWebhookConfigurations).NotTo(BeNil())

				var validatedVersions []string
				for _, validatingWebhookConfiguration := range validatingWebhookConfigurations {
					validatedVersions = append(validatedVersions, validatingWebhookConfiguration.Webhooks[0].Rules[0].APIVersions...)
				}

				Expect(len(validatedVersions)).To(Equal(len(constants.PodGroupValidatedVersions())))
				Expect(validatedVersions).To(ConsistOf(constants.PodGroupValidatedVersions()))
			})

			It("should use the same secret in all webhook configurations", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(len(objects)).To(BeNumerically(">", 1))

				secret := *test_utils.FindTypeInObjects[*corev1.Secret](objects)
				Expect(secret).NotTo(BeNil())
				Expect(secret.Data).To(HaveKey("tls.crt"))
				Expect(secret.Data).To(HaveKey("tls.key"))

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(BeNumerically(">", 0))

				for _, webhookConfig := range validatingWebhookConfigurations {
					Expect(webhookConfig.Webhooks).To(HaveLen(1))
					// Check that the webhook has a CABundle and it's not empty
					Expect(webhookConfig.Webhooks[0].ClientConfig.CABundle).To(Equal(secret.Data[certKey]))
					// Check that the service name is correct
					Expect(webhookConfig.Webhooks[0].ClientConfig.Service.Name).To(Equal("podgroup-controller"))
				}
			})

			It("should reissue a webhook certificate whose private key is missing", func(ctx context.Context) {
				dnsName := "podgroup-controller." + kaiConfig.Spec.Namespace + ".svc"
				cert, _, err := generate.GenerateSelfSignedCert(dnsName, []string{dnsName})
				Expect(err).ToNot(HaveOccurred())
				Expect(fakeKubeClient.Create(ctx, &corev1.Secret{
					ObjectMeta: metav1.ObjectMeta{Name: secretName, Namespace: kaiConfig.Spec.Namespace},
					Data:       map[string][]byte{certKey: cert},
				})).To(Succeed())

				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				secret := *test_utils.FindTypeInObjects[*corev1.Secret](objects)
				Expect(secret.Data[certKey]).NotTo(Equal(cert))
				Expect(secret.Data).To(HaveKey(keyKey))
				Expect(generate.TLSUsable(secret.Data[certKey], secret.Data[keyKey], dnsName)).To(BeTrue())
			})

			It("should keep a still-valid webhook certificate", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				secret := *test_utils.FindTypeInObjects[*corev1.Secret](objects)
				Expect(fakeKubeClient.Create(ctx, secret.DeepCopy())).To(Succeed())

				nextObjects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				nextSecret := *test_utils.FindTypeInObjects[*corev1.Secret](nextObjects)
				Expect(nextSecret.Data).To(Equal(secret.Data))
			})

			It("should name validating webhooks from WebhookConfigurationNamePrefix", func(ctx context.Context) {
				kaiConfig.Spec.PodGroupController.Webhooks.WebhookConfigurationNamePrefix = ptr.To("custom-podgroup-validation-")

				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(validatingWebhookConfigurations).To(HaveLen(len(constants.PodGroupValidatedVersions())))

				var names []string
				for _, webhookConfig := range validatingWebhookConfigurations {
					names = append(names, webhookConfig.Name)
				}
				var expected []string
				for _, version := range constants.PodGroupValidatedVersions() {
					expected = append(expected, "custom-podgroup-validation-"+version)
				}
				Expect(names).To(ConsistOf(expected))
			})

			It("should not return validating webhooks when flag is off", func(ctx context.Context) {
				noValidationKAIConfig := kaiConfig.DeepCopy()
				noValidationKAIConfig.Spec.PodGroupController.Webhooks.EnableValidation = ptr.To(false)

				objects, err := pg.DesiredState(ctx, fakeKubeClient, noValidationKAIConfig)
				Expect(err).To(BeNil())
				Expect(len(objects)).To(BeNumerically(">", 1))

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(Equal(0))
				Expect(validatingWebhookConfigurations).To(BeNil())
			})

			It("the validating webhooks should keep labels from existing validating webhooks", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(BeNumerically(">", 0))

				validatingWebhookConfiguration := validatingWebhookConfigurations[0]
				maps.Copy(validatingWebhookConfiguration.Labels, map[string]string{
					"foo": "bar",
				})
				validatingWebhookConfiguration.SetOwnerReferences([]metav1.OwnerReference{kaiConfigOwnerRef(kaiConfig)})
				Expect(fakeKubeClient.Create(ctx, validatingWebhookConfiguration)).To(Succeed())

				objects, err = pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				validatingWebhookConfigurations = test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(BeNumerically(">", 0))

				validatingWebhookConfiguration = validatingWebhookConfigurations[0]

				Expect(validatingWebhookConfiguration.Labels).To(HaveKeyWithValue("foo", "bar"))
			})

			It("should adopt validating webhooks owned by a previous Config with the same name", func(ctx context.Context) {
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				validatingWebhookConfigurations := test_utils.FindTypesInObjects[*v1.ValidatingWebhookConfiguration](objects)
				Expect(len(validatingWebhookConfigurations)).To(BeNumerically(">", 0))

				validatingWebhookConfiguration := validatingWebhookConfigurations[0]
				previousOwner := kaiConfigOwnerRef(kaiConfig)
				previousOwner.UID = "deleted-config-uid"
				validatingWebhookConfiguration.SetOwnerReferences([]metav1.OwnerReference{previousOwner})
				Expect(fakeKubeClient.Create(ctx, validatingWebhookConfiguration)).To(Succeed())

				_, err = pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
			})

			It("should not overwrite validating webhooks owned by another application", func(ctx context.Context) {
				kaiConfig.Spec.PodGroupController.Webhooks.WebhookConfigurationNamePrefix = ptr.To("foreign-podgroup-")
				foreignName := "foreign-podgroup-" + constants.PodGroupValidatedVersions()[0]
				Expect(fakeKubeClient.Create(ctx, &v1.ValidatingWebhookConfiguration{
					ObjectMeta: metav1.ObjectMeta{
						Name: foreignName,
						OwnerReferences: []metav1.OwnerReference{{
							APIVersion: "apps/v1",
							Kind:       "Deployment",
							Name:       "other-app",
							UID:        "other-uid",
							Controller: ptr.To(true),
						}},
					},
				})).To(Succeed())

				_, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(MatchError(ContainSubstring("already exists and is owned by Deployment/other-app")))
			})
		})

		Context("PodDisruptionBudget", func() {
			It("includes PDB when HA and enabled with matching deployment selector", func(ctx context.Context) {
				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(2))
				kaiConfig.Spec.PodGroupController.Service.PodDisruptionBudget = &common.PodDisruptionBudget{
					Enabled:        ptr.To(true),
					MaxUnavailable: ptr.To(int32(1)),
				}

				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())

				pdbs := test_utils.FindTypesInObjects[*policyv1.PodDisruptionBudget](objects)
				Expect(pdbs).To(HaveLen(1))
				Expect(pdbs[0].Name).To(Equal(defaultResourceName))
				Expect(pdbs[0].Namespace).To(Equal(constants.DefaultKAINamespace))
				Expect(pdbs[0].Spec.MaxUnavailable).NotTo(BeNil())
				Expect(pdbs[0].Spec.MaxUnavailable.IntVal).To(Equal(int32(1)))

				deploymentT := test_utils.FindTypeInObjects[*appsv1.Deployment](objects)
				Expect(deploymentT).NotTo(BeNil())
				Expect(pdbs[0].Spec.Selector.MatchLabels).To(HaveKeyWithValue("app", (*deploymentT).Spec.Template.Labels["app"]))
			})

			It("drops the PDB from the desired state when scaled to one replica or disabled", func(ctx context.Context) {
				existing := &policyv1.PodDisruptionBudget{
					ObjectMeta: metav1.ObjectMeta{
						Name:      defaultResourceName,
						Namespace: constants.DefaultKAINamespace,
					},
				}
				fakeKubeClient = fake.NewClientBuilder().WithObjects(existing).Build()
				kaiConfig.Spec.PodGroupController.Service.PodDisruptionBudget = &common.PodDisruptionBudget{
					Enabled: ptr.To(true),
				}

				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(2))
				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(test_utils.FindTypesInObjects[*policyv1.PodDisruptionBudget](objects)).To(HaveLen(1))

				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(1))
				objects, err = pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(test_utils.FindTypesInObjects[*policyv1.PodDisruptionBudget](objects)).To(BeEmpty())

				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(2))
				kaiConfig.Spec.PodGroupController.Service.PodDisruptionBudget.Enabled = ptr.To(false)
				objects, err = pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(test_utils.FindTypesInObjects[*policyv1.PodDisruptionBudget](objects)).To(BeEmpty())
			})

			It("omits PDB when HA and the PDB config is left to defaults", func(ctx context.Context) {
				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(2))

				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(*kaiConfig.Spec.PodGroupController.Service.PodDisruptionBudget.Enabled).To(BeFalse())
				Expect(test_utils.FindTypesInObjects[*policyv1.PodDisruptionBudget](objects)).To(BeEmpty())
			})

			It("returns empty desired state when the podgroup controller is disabled", func(ctx context.Context) {
				kaiConfig.Spec.PodGroupController.Service.Enabled = ptr.To(false)
				kaiConfig.Spec.PodGroupController.Replicas = ptr.To(int32(2))
				kaiConfig.Spec.PodGroupController.Service.PodDisruptionBudget = &common.PodDisruptionBudget{
					Enabled: ptr.To(true),
				}

				objects, err := pg.DesiredState(ctx, fakeKubeClient, kaiConfig)
				Expect(err).To(BeNil())
				Expect(objects).To(BeEmpty())
			})
		})
	})
})

func kaiConfigOwnerRef(kaiConfig *kaiv1.Config) metav1.OwnerReference {
	return metav1.OwnerReference{
		APIVersion: kaiv1.GroupVersion.String(),
		Kind:       "Config",
		Name:       kaiConfig.Name,
		UID:        kaiConfig.UID,
		Controller: ptr.To(true),
	}
}

func kaiConfigForPodGrouper() *kaiv1.Config {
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
	kaiConfig.Spec.PodGroupController.Service.Enabled = ptr.To(true)

	return kaiConfig
}
