# Copyright Amazon.com Inc. or its affiliates. All Rights Reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License"). You may
# not use this file except in compliance with the License. A copy of the
# License is located at
#
#	 http://aws.amazon.com/apache2.0/
#
# or in the "license" file accompanying this file. This file is distributed
# on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either
# express or implied. See the License for the specific language governing
# permissions and limitations under the License.

"""Integration tests for the ScalingPlan resource.
"""

import pytest
import time
import logging

from botocore.exceptions import ClientError, EndpointConnectionError

from acktest.resources import random_suffix_name
from acktest.k8s import resource as k8s
from e2e import service_marker, CRD_GROUP, CRD_VERSION, load_autoscalingplans_resource
from e2e.replacement_values import REPLACEMENT_VALUES

RESOURCE_PLURAL = "scalingplans"
# Fixed observation window, not a resync period: the default resync is 10 h, so none
# occurs here. It catches spurious updates that status or delta comparison would trigger
# after the plan settles.
CHURN_WAIT_SECONDS = 120
SYNC_WAIT_PERIODS = 30
SYNC_PERIOD_SECONDS = 20
# DescribeScalingPlans can lag behind a create or update by several seconds.
# The AWS-side waits use the same total budget as the create wait in
# _wait_for_synced, because real transitions can take minutes.
PLAN_POLL_SECONDS = 10
PLAN_WAIT_SECONDS = SYNC_WAIT_PERIODS * SYNC_PERIOD_SECONDS


def _describe_scaling_plan(autoscalingplans_client, name):
    try:
        response = autoscalingplans_client.describe_scaling_plans(ScalingPlanNames=[name])
    except autoscalingplans_client.exceptions.ObjectNotFoundException:
        return []
    return response["ScalingPlans"]


def _plan_has_capacity(plan, min_capacity, max_capacity):
    instructions = plan.get("ScalingInstructions") or []
    if not instructions:
        return False
    instruction = instructions[0]
    return (
        plan.get("StatusCode") == "Active"
        and instruction["MinCapacity"] == min_capacity
        and instruction["MaxCapacity"] == max_capacity
    )


def _wait_for_aws_plan(autoscalingplans_client, name, predicate, description,
                       timeout=PLAN_WAIT_SECONDS, poll_seconds=PLAN_POLL_SECONDS):
    """Polls DescribeScalingPlans until the plan satisfies predicate and returns
    that plan. A single Describe call right after a create or update may return
    stale instructions, and may fail transiently, so errors are retried until the
    deadline and the result is not trusted until the predicate holds.
    """
    plan = None
    last_error = None
    deadline = time.monotonic() + timeout
    while True:
        try:
            plans = _describe_scaling_plan(autoscalingplans_client, name)
        except (ClientError, EndpointConnectionError) as error:
            last_error = error
        else:
            if len(plans) == 1:
                plan = plans[0]
                if predicate(plan):
                    return plan
        if time.monotonic() >= deadline:
            pytest.fail(
                f"scaling plan {name} did not reach {description} within {timeout}s, "
                f"last seen: {plan}, last error: {last_error}"
            )
        time.sleep(poll_seconds)


def _wait_for_synced(ref, generation=0, wait_periods=SYNC_WAIT_PERIODS,
                     period_length=SYNC_PERIOD_SECONDS):
    """Waits until the resource is synced at the given generation with an
    Active scaling plan in AWS.
    """
    resource = None
    for _ in range(wait_periods):
        resource = k8s.get_resource(ref)
        status = resource.get("status", {})
        current_generation = resource["metadata"]["generation"]
        synced = any(
            condition["type"] == "ACK.ResourceSynced" and condition["status"] == "True"
            for condition in status.get("conditions", [])
        )
        if current_generation >= generation and synced and status.get("statusCode") == "Active":
            return resource
        time.sleep(period_length)
    pytest.fail(f"scaling plan did not sync generation {generation}: {resource.get('status', {})}")


@pytest.fixture(scope="module")
def scaling_plan():
    resource_name = random_suffix_name("ack-scaling-plan", 32)

    replacements = REPLACEMENT_VALUES.copy()
    replacements["SCALING_PLAN_NAME"] = resource_name

    resource_data = load_autoscalingplans_resource(
        "scaling_plan",
        additional_replacements=replacements,
    )
    logging.debug(resource_data)

    ref = k8s.CustomResourceReference(
        CRD_GROUP, CRD_VERSION, RESOURCE_PLURAL,
        resource_name, namespace="default",
    )
    k8s.create_custom_resource(ref, resource_data)
    cr = k8s.wait_resource_consumed_by_controller(ref)
    assert cr is not None

    yield ref, resource_name

    # Teardown, in case a test failed before the resource was deleted
    if k8s.get_resource_exists(ref):
        _, deleted = k8s.delete_custom_resource(ref, 60, 10)
        assert deleted


@service_marker
@pytest.mark.canary
class TestScalingPlan:
    def test_create(self, autoscalingplans_client, scaling_plan):
        ref, name = scaling_plan
        cr = _wait_for_synced(ref)

        plan = _wait_for_aws_plan(
            autoscalingplans_client, name,
            lambda p: p["StatusCode"] == "Active",
            "Active",
        )

        assert plan["ScalingPlanVersion"] == 1
        assert cr["status"]["statusCode"] == "Active"
        assert cr["status"]["scalingPlanVersion"] == plan["ScalingPlanVersion"]

    def test_no_reconciliation_churn(self, autoscalingplans_client, scaling_plan):
        """Test that the controller does not update the scaling plan after it is
        synced when the spec has not changed.

        Server-side defaults or reordered scaling instructions must not cause
        the controller to submit an update, which would move the plan into
        UpdateInProgress and reset its StatusStartTime.
        """
        ref, name = scaling_plan
        desired = _wait_for_synced(ref)["spec"]["scalingInstructions"][0]
        baseline_plan = _wait_for_aws_plan(
            autoscalingplans_client, name,
            lambda plan: _plan_has_capacity(
                plan, desired["minCapacity"], desired["maxCapacity"],
            ),
            "the desired scaling instructions and Active",
        )

        # Take the baseline only once AWS reflects the spec, so that a stale
        # Describe is not mistaken for churn.
        before = _wait_for_synced(ref)
        generation = before["metadata"]["generation"]
        status_start_time = before["status"]["statusStartTime"]
        assert "StatusStartTime" in baseline_plan, (
            f"DescribeScalingPlans did not return StatusStartTime for {name}: {baseline_plan}"
        )
        aws_status_start_time = baseline_plan["StatusStartTime"]

        time.sleep(CHURN_WAIT_SECONDS)

        after = _wait_for_synced(ref)
        assert after["metadata"]["generation"] == generation
        assert after["status"]["statusStartTime"] == status_start_time

        # This wait only tolerates a stale Describe. Churn is detected by the
        # StatusStartTime and generation asserts, not by this predicate.
        final_plan = _wait_for_aws_plan(
            autoscalingplans_client, name,
            lambda plan: plan["StatusCode"] == "Active",
            "Active",
        )
        assert "StatusStartTime" in final_plan, (
            f"DescribeScalingPlans did not return StatusStartTime for {name}: {final_plan}"
        )
        assert final_plan["StatusStartTime"] == aws_status_start_time

    def test_update_max_capacity(self, autoscalingplans_client, scaling_plan):
        ref, name = scaling_plan
        cr = _wait_for_synced(ref)

        instruction = {**cr["spec"]["scalingInstructions"][0], "maxCapacity": 10}
        patched = k8s.patch_custom_resource(
            ref, {"spec": {"scalingInstructions": [instruction]}}
        )
        _wait_for_synced(ref, patched["metadata"]["generation"])

        plan = _wait_for_aws_plan(
            autoscalingplans_client, name,
            lambda p: _plan_has_capacity(p, instruction["minCapacity"], 10),
            "MaxCapacity 10 and Active",
        )

        # The CR status catches up with AWS on the controller's next reconcile,
        # so poll it rather than reading it once.
        deadline = time.monotonic() + PLAN_WAIT_SECONDS
        while True:
            cr = k8s.get_resource(ref)
            status = cr.get("status", {})
            if (
                status.get("statusCode") == plan["StatusCode"]
                and status.get("scalingPlanVersion") == plan["ScalingPlanVersion"]
            ):
                break
            if time.monotonic() >= deadline:
                pytest.fail(
                    f"CR status did not match AWS for scaling plan {name} within "
                    f"{PLAN_WAIT_SECONDS}s: AWS StatusCode={plan['StatusCode']} "
                    f"ScalingPlanVersion={plan['ScalingPlanVersion']}, "
                    f"last CR status: {status}"
                )
            time.sleep(PLAN_POLL_SECONDS)

    def test_delete(self, autoscalingplans_client, scaling_plan):
        ref, name = scaling_plan
        _wait_for_synced(ref)

        _, deleted = k8s.delete_custom_resource(ref, 60, 10)
        assert deleted

        assert _describe_scaling_plan(autoscalingplans_client, name) == []
