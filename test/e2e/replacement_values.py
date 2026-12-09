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
"""Stores the values used by each of the integration tests for replacing the
Auto Scaling Plans-specific test variables.
"""

from e2e.bootstrap_resources import TAG_KEY, get_bootstrap_resources

def get_replacement_values():
    """Get replacement values from bootstrap resources."""
    try:
        table = get_bootstrap_resources().DynamoDBTable
        return {
            "TABLE_NAME": table.name,
            "TAG_KEY": TAG_KEY,
            "TAG_VALUE": table.name,
        }
    except FileNotFoundError:
        # The bootstrap file only exists after service_bootstrap has run. Any
        # other error means the bootstrap is broken and should fail loudly.
        return {
            "TABLE_NAME": "",
            "TAG_KEY": TAG_KEY,
            "TAG_VALUE": "",
        }

REPLACEMENT_VALUES = get_replacement_values()
