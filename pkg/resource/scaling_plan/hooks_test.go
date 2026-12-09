// Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License"). You may
// not use this file except in compliance with the License. A copy of the
// License is located at
//
//     http://aws.amazon.com/apache2.0/
//
// or in the "license" file accompanying this file. This file is distributed
// on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
// express or implied. See the License for the specific language governing
// permissions and limitations under the License.

package scaling_plan

import (
	"testing"

	ackcompare "github.com/aws-controllers-k8s/runtime/pkg/compare"
	ackcondition "github.com/aws-controllers-k8s/runtime/pkg/condition"
	"github.com/aws/aws-sdk-go-v2/aws"
	corev1 "k8s.io/api/core/v1"

	svcapitypes "github.com/aws-controllers-k8s/autoscalingplans-controller/apis/v1alpha1"
)

const instructionsPath = "Spec.ScalingInstructions"

func newInstruction(namespace, resourceID, dimension string, mutate func(*svcapitypes.ScalingInstruction)) *svcapitypes.ScalingInstruction {
	instruction := &svcapitypes.ScalingInstruction{
		ServiceNamespace:  aws.String(namespace),
		ResourceID:        aws.String(resourceID),
		ScalableDimension: aws.String(dimension),
		MinCapacity:       aws.Int64(1),
		MaxCapacity:       aws.Int64(5),
		TargetTrackingConfigurations: []*svcapitypes.TargetTrackingConfiguration{
			{
				PredefinedScalingMetricSpecification: &svcapitypes.PredefinedScalingMetricSpecification{
					PredefinedScalingMetricType: aws.String("DynamoDBReadCapacityUtilization"),
				},
				TargetValue: aws.Float64(70),
			},
		},
	}
	if mutate != nil {
		mutate(instruction)
	}
	return instruction
}

func newScalingPlanResource(instructions ...*svcapitypes.ScalingInstruction) *resource {
	return &resource{ko: &svcapitypes.ScalingPlan{
		Spec: svcapitypes.ScalingPlanSpec{
			ScalingInstructions: instructions,
		},
	}}
}

func predefinedTargetTracking(metricType string, targetValue float64, disableScaleIn *bool) *svcapitypes.TargetTrackingConfiguration {
	return &svcapitypes.TargetTrackingConfiguration{
		PredefinedScalingMetricSpecification: &svcapitypes.PredefinedScalingMetricSpecification{
			PredefinedScalingMetricType: aws.String(metricType),
		},
		TargetValue:    aws.Float64(targetValue),
		DisableScaleIn: disableScaleIn,
	}
}

func TestCompareScalingInstructions(t *testing.T) {
	tests := []struct {
		name      string
		desired   []*svcapitypes.ScalingInstruction
		latest    []*svcapitypes.ScalingInstruction
		wantDelta bool
	}{
		{
			name: "identical instructions",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
		},
		{
			name: "reordered instructions are not a difference",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
				newInstruction("dynamodb", "table/b", "dynamodb:table:WriteCapacityUnits", nil),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/b", "dynamodb:table:WriteCapacityUnits", nil),
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
		},
		{
			name: "unset fields with documented defaults in latest are not a difference",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.DisableDynamicScaling = aws.Bool(false)
					i.ScalingPolicyUpdateBehavior = aws.String("KeepExternalPolicies")
					i.TargetTrackingConfigurations[0].DisableScaleIn = aws.Bool(false)
				}),
			},
		},
		{
			name: "scaling policy update behavior unset in latest is write-only",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.ScalingPolicyUpdateBehavior = aws.String("ReplaceExternalPolicies")
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
		},
		{
			name: "predictive scaling defaults are ignored when predictive scaling is configured",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.PredictiveScalingMaxCapacityBuffer = aws.Int64(10)
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.PredictiveScalingMaxCapacityBuffer = aws.Int64(10)
					i.PredictiveScalingMode = aws.String("ForecastAndScale")
					i.PredictiveScalingMaxCapacityBehavior = aws.String("SetForecastCapacityToMaxCapacity")
					i.ScheduledActionBufferTime = aws.Int64(300)
				}),
			},
		},
		{
			name: "predictive scaling defaults are a difference when predictive scaling is not configured",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.PredictiveScalingMode = aws.String("ForecastAndScale")
				}),
			},
			wantDelta: true,
		},
		{
			name: "max capacity change is a difference",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.MaxCapacity = aws.Int64(10)
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil),
			},
			wantDelta: true,
		},
		{
			name:      "instruction added is a difference",
			desired:   []*svcapitypes.ScalingInstruction{newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", nil)},
			latest:    nil,
			wantDelta: true,
		},
		{
			name: "nil and empty target tracking configurations are equal",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = nil
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = []*svcapitypes.TargetTrackingConfiguration{}
				}),
			},
		},
		{
			name: "nil and empty metric dimensions are equal",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.CustomizedLoadMetricSpecification = &svcapitypes.CustomizedLoadMetricSpecification{
						MetricName: aws.String("Load"),
						Namespace:  aws.String("App"),
						Statistic:  aws.String("Average"),
					}
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.CustomizedLoadMetricSpecification = &svcapitypes.CustomizedLoadMetricSpecification{
						MetricName: aws.String("Load"),
						Namespace:  aws.String("App"),
						Statistic:  aws.String("Average"),
						Dimensions: []*svcapitypes.MetricDimension{},
					}
				}),
			},
		},
		{
			name: "reordered target tracking configurations pair by metric",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = []*svcapitypes.TargetTrackingConfiguration{
						predefinedTargetTracking("DynamoDBWriteCapacityUtilization", 50, nil),
						predefinedTargetTracking("DynamoDBReadCapacityUtilization", 70, nil),
					}
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = []*svcapitypes.TargetTrackingConfiguration{
						predefinedTargetTracking("DynamoDBReadCapacityUtilization", 70, aws.Bool(false)),
						predefinedTargetTracking("DynamoDBWriteCapacityUtilization", 50, aws.Bool(false)),
					}
				}),
			},
		},
		{
			name: "reordered target tracking configurations with a changed target are a difference",
			desired: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = []*svcapitypes.TargetTrackingConfiguration{
						predefinedTargetTracking("DynamoDBWriteCapacityUtilization", 60, nil),
						predefinedTargetTracking("DynamoDBReadCapacityUtilization", 70, nil),
					}
				}),
			},
			latest: []*svcapitypes.ScalingInstruction{
				newInstruction("dynamodb", "table/a", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
					i.TargetTrackingConfigurations = []*svcapitypes.TargetTrackingConfiguration{
						predefinedTargetTracking("DynamoDBReadCapacityUtilization", 70, aws.Bool(false)),
						predefinedTargetTracking("DynamoDBWriteCapacityUtilization", 50, aws.Bool(false)),
					}
				}),
			},
			wantDelta: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := newScalingPlanResource(tt.desired...)
			b := newScalingPlanResource(tt.latest...)
			delta := ackcompare.NewDelta()
			compareScalingInstructions(delta, a, b)
			if got := delta.DifferentAt(instructionsPath); got != tt.wantDelta {
				t.Fatalf("DifferentAt(%s) = %v, want %v", instructionsPath, got, tt.wantDelta)
			}
		})
	}
}

func TestCompareScalingInstructionsDoesNotMutateInputs(t *testing.T) {
	a := newScalingPlanResource(newInstruction("dynamodb", "table/b", "dynamodb:table:ReadCapacityUnits", nil))
	b := newScalingPlanResource(newInstruction("dynamodb", "table/b", "dynamodb:table:ReadCapacityUnits", func(i *svcapitypes.ScalingInstruction) {
		i.DisableDynamicScaling = aws.Bool(false)
	}))
	compareScalingInstructions(ackcompare.NewDelta(), a, b)
	if b.ko.Spec.ScalingInstructions[0].DisableDynamicScaling == nil {
		t.Fatalf("latest DisableDynamicScaling was cleared on the input resource")
	}
}

func TestSetFailedStatusCondition(t *testing.T) {
	tests := []struct {
		name       string
		statusCode *string
		wantSynced *corev1.ConditionStatus
	}{
		{
			name:       "creation failed",
			statusCode: aws.String("CreationFailed"),
			wantSynced: conditionStatus(corev1.ConditionFalse),
		},
		{
			name:       "update failed",
			statusCode: aws.String("UpdateFailed"),
			wantSynced: conditionStatus(corev1.ConditionFalse),
		},
		{
			name:       "deletion failed",
			statusCode: aws.String("DeletionFailed"),
			wantSynced: conditionStatus(corev1.ConditionFalse),
		},
		{
			name:       "active leaves conditions untouched",
			statusCode: aws.String("Active"),
		},
		{
			name: "missing status code leaves conditions untouched",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newScalingPlanResource()
			r.ko.Status.StatusCode = tt.statusCode
			r.ko.Status.StatusMessage = aws.String("message from AWS")
			setFailedStatusCondition(r)
			synced := ackcondition.Synced(r)
			if tt.wantSynced == nil {
				if synced != nil {
					t.Fatalf("expected no Synced condition, got %v", *synced)
				}
				return
			}
			if synced == nil {
				t.Fatalf("expected a Synced condition")
			}
			if synced.Status != *tt.wantSynced {
				t.Fatalf("Synced status = %v, want %v", synced.Status, *tt.wantSynced)
			}
			if synced.Reason == nil || *synced.Reason != *tt.statusCode {
				t.Fatalf("Synced reason = %v, want %s", synced.Reason, *tt.statusCode)
			}
			if synced.Message == nil || *synced.Message != "message from AWS" {
				t.Fatalf("Synced message = %v, want message from AWS", synced.Message)
			}
		})
	}
}

func conditionStatus(s corev1.ConditionStatus) *corev1.ConditionStatus {
	return &s
}
