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
	"fmt"
	"reflect"
	"sort"

	ackcompare "github.com/aws-controllers-k8s/runtime/pkg/compare"
	ackcondition "github.com/aws-controllers-k8s/runtime/pkg/condition"
	"github.com/aws/aws-sdk-go-v2/aws"
	corev1 "k8s.io/api/core/v1"

	svcapitypes "github.com/aws-controllers-k8s/autoscalingplans-controller/apis/v1alpha1"
)

// scalingInstructionKey identifies a scaling instruction. AWS returns the
// instructions of a scaling plan in an order that doesn't match the spec, so
// they are sorted by this key before they are compared.
func scalingInstructionKey(instruction *svcapitypes.ScalingInstruction) string {
	return aws.ToString(instruction.ServiceNamespace) + "|" +
		aws.ToString(instruction.ResourceID) + "|" +
		aws.ToString(instruction.ScalableDimension)
}

// targetTrackingKey identifies a target tracking configuration by the metric
// it tracks. The configurations of an instruction are sorted by this key, so
// that they pair up by metric rather than by position.
func targetTrackingKey(configuration *svcapitypes.TargetTrackingConfiguration) string {
	key := ""
	if predefined := configuration.PredefinedScalingMetricSpecification; predefined != nil {
		key += "predefined|" + aws.ToString(predefined.PredefinedScalingMetricType) + "|" + aws.ToString(predefined.ResourceLabel)
	}
	if customized := configuration.CustomizedScalingMetricSpecification; customized != nil {
		key += "customized|" + aws.ToString(customized.MetricName) + "|" + aws.ToString(customized.Namespace) + "|" + aws.ToString(customized.Statistic)
	}
	return key
}

// nilIfEmptyDimensions returns nil for an empty slice, so that an empty list
// from the spec and an absent list from AWS compare as equal.
func nilIfEmptyDimensions(dimensions []*svcapitypes.MetricDimension) []*svcapitypes.MetricDimension {
	if len(dimensions) == 0 {
		return nil
	}
	return dimensions
}

// normalizeInstructionCopy normalizes an instruction copy in place: empty
// lists become nil, and the target tracking configurations are sorted by
// metric so they can be paired with the other side.
func normalizeInstructionCopy(instruction *svcapitypes.ScalingInstruction) {
	if instruction.CustomizedLoadMetricSpecification != nil {
		instruction.CustomizedLoadMetricSpecification.Dimensions = nilIfEmptyDimensions(
			instruction.CustomizedLoadMetricSpecification.Dimensions)
	}
	if len(instruction.TargetTrackingConfigurations) == 0 {
		instruction.TargetTrackingConfigurations = nil
		return
	}
	for _, configuration := range instruction.TargetTrackingConfigurations {
		if configuration != nil && configuration.CustomizedScalingMetricSpecification != nil {
			configuration.CustomizedScalingMetricSpecification.Dimensions = nilIfEmptyDimensions(
				configuration.CustomizedScalingMetricSpecification.Dimensions)
		}
	}
	sort.SliceStable(instruction.TargetTrackingConfigurations, func(i, j int) bool {
		return targetTrackingKey(instruction.TargetTrackingConfigurations[i]) < targetTrackingKey(instruction.TargetTrackingConfigurations[j])
	})
}

// copyScalingInstructions returns a sorted deep copy of the instructions, with
// empty lists normalized to nil.
func copyScalingInstructions(instructions []*svcapitypes.ScalingInstruction) []*svcapitypes.ScalingInstruction {
	copied := make([]*svcapitypes.ScalingInstruction, 0, len(instructions))
	for _, instruction := range instructions {
		if instruction != nil {
			instructionCopy := instruction.DeepCopy()
			normalizeInstructionCopy(instructionCopy)
			copied = append(copied, instructionCopy)
		}
	}
	sort.SliceStable(copied, func(i, j int) bool {
		return scalingInstructionKey(copied[i]) < scalingInstructionKey(copied[j])
	})
	return copied
}

// normalizeScalingInstruction clears the fields of the latest instruction
// that AWS fills in with a documented default when the desired instruction
// leaves them unset, so that the default is not reported as a difference.
// Fields that AWS doesn't return are cleared on both sides, so they are
// treated as write-only.
func normalizeScalingInstruction(desired, latest *svcapitypes.ScalingInstruction) {
	if desired.DisableDynamicScaling == nil && latest.DisableDynamicScaling != nil && !*latest.DisableDynamicScaling {
		latest.DisableDynamicScaling = nil
	}
	if latest.ScalingPolicyUpdateBehavior == nil {
		desired.ScalingPolicyUpdateBehavior = nil
	} else if desired.ScalingPolicyUpdateBehavior == nil && *latest.ScalingPolicyUpdateBehavior == "KeepExternalPolicies" {
		latest.ScalingPolicyUpdateBehavior = nil
	}
	if len(desired.TargetTrackingConfigurations) == len(latest.TargetTrackingConfigurations) {
		for i := range desired.TargetTrackingConfigurations {
			d, l := desired.TargetTrackingConfigurations[i], latest.TargetTrackingConfigurations[i]
			if d == nil || l == nil || targetTrackingKey(d) != targetTrackingKey(l) {
				continue
			}
			if d.DisableScaleIn == nil && l.DisableScaleIn != nil && !*l.DisableScaleIn {
				l.DisableScaleIn = nil
			}
		}
	}
	// The predictive scaling defaults only apply when predictive scaling is
	// configured in the spec.
	if desired.PredictiveScalingMode != nil || desired.PredictiveScalingMaxCapacityBehavior != nil || desired.PredictiveScalingMaxCapacityBuffer != nil {
		if desired.PredictiveScalingMode == nil && latest.PredictiveScalingMode != nil && *latest.PredictiveScalingMode == "ForecastAndScale" {
			latest.PredictiveScalingMode = nil
		}
		if desired.PredictiveScalingMaxCapacityBehavior == nil && latest.PredictiveScalingMaxCapacityBehavior != nil && *latest.PredictiveScalingMaxCapacityBehavior == "SetForecastCapacityToMaxCapacity" {
			latest.PredictiveScalingMaxCapacityBehavior = nil
		}
		if desired.ScheduledActionBufferTime == nil && latest.ScheduledActionBufferTime != nil && *latest.ScheduledActionBufferTime == 300 {
			latest.ScheduledActionBufferTime = nil
		}
	}
}

// compareScalingInstructions adds a delta for Spec.ScalingInstructions when
// the desired and latest instructions differ. The instructions are compared
// without regard to their order, to nil versus empty lists, and without the
// server-side defaults.
func compareScalingInstructions(delta *ackcompare.Delta, a, b *resource) {
	if a == nil || b == nil || a.ko == nil || b.ko == nil {
		return
	}
	desired := copyScalingInstructions(a.ko.Spec.ScalingInstructions)
	latest := copyScalingInstructions(b.ko.Spec.ScalingInstructions)
	if len(desired) == len(latest) {
		for i := range desired {
			if scalingInstructionKey(desired[i]) == scalingInstructionKey(latest[i]) {
				normalizeScalingInstruction(desired[i], latest[i])
			}
		}
	}
	if !reflect.DeepEqual(desired, latest) {
		delta.Add("Spec.ScalingInstructions", a.ko.Spec.ScalingInstructions, b.ko.Spec.ScalingInstructions)
	}
}

// setFailedStatusCondition marks the resource as not synced when AWS reports
// that the scaling plan failed. The generated Synced condition only follows
// the Synced status list, so the failure is set here by hand, and it is kept
// because the generated code doesn't overwrite an existing Synced condition.
func setFailedStatusCondition(r *resource) {
	if r == nil || r.ko == nil || r.ko.Status.StatusCode == nil {
		return
	}
	statusCode := *r.ko.Status.StatusCode
	switch statusCode {
	case "CreationFailed", "UpdateFailed", "DeletionFailed":
	default:
		return
	}
	message := fmt.Sprintf("scaling plan is in %s state", statusCode)
	if r.ko.Status.StatusMessage != nil && *r.ko.Status.StatusMessage != "" {
		message = *r.ko.Status.StatusMessage
	}
	ackcondition.SetSynced(r, corev1.ConditionFalse, &message, &statusCode)
}
