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

"""Declares the structure of the bootstrapped resources and provides a loader
for them.
"""

from dataclasses import dataclass
from acktest.bootstrapping import Resources
from acktest.bootstrapping.dynamodb import Table
from e2e import bootstrap_directory

# Tag key used to select the bootstrapped DynamoDB table with the scaling
# plan's ApplicationSource tag filter. The tag value is the table name, which
# is unique per bootstrap.
TAG_KEY = "ack-scaling-plan-e2e"

@dataclass
class TaggedDynamoDBTable(Table):
    """A provisioned DynamoDB table that carries the TAG_KEY tag."""
    tag_key: str = TAG_KEY

    def bootstrap(self):
        super().bootstrap()
        self.dynamodb_client.get_waiter("table_exists").wait(TableName=self.name)
        table_arn = self.dynamodb_client.describe_table(TableName=self.name)["Table"]["TableArn"]
        self.dynamodb_client.tag_resource(
            ResourceArn=table_arn,
            Tags=[{"Key": self.tag_key, "Value": self.name}],
        )

@dataclass
class BootstrapResources(Resources):
    DynamoDBTable: TaggedDynamoDBTable = None

_bootstrap_resources = None

def get_bootstrap_resources(bootstrap_file_name: str = "bootstrap.pkl") -> BootstrapResources:
    global _bootstrap_resources
    if _bootstrap_resources is None:
        _bootstrap_resources = BootstrapResources.deserialize(bootstrap_directory, bootstrap_file_name=bootstrap_file_name)
    return _bootstrap_resources
