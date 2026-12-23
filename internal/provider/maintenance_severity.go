// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package provider

import (
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
)

// MaintenanceRollingRestart promises that connections merely blip and
// reconnect while nodes restart one at a time, with high availability
// preserved throughout (see api/core/v1alpha1.MaintenanceRollingRestart).
// That only holds when a second engine replica is up to take over while the
// first one restarts. With a single running replica, that one instance
// restarting IS the outage: writes fail for as long as the pod takes to
// come back, which is exactly MaintenanceDowntime's "service unavailable
// for a window; writes pause until the action completes" -- so that is
// what gets reported instead, letting the owner weigh a real outage window
// rather than being told to expect a brief blip.
//
// engineRestartSeverity classifies an action that rolls only the engine
// (MySQL) pods -- currently just the mysqld_exporter sidecar image -- read
// off the live cluster (not the desired spec a Sync in progress hasn't
// applied yet, since that's what will actually be rolled if the action
// proceeds this pass).
func engineRestartSeverity(live *psv1.PerconaServerMySQL) controller.MaintenanceSeverity {
	if engineSize(live) <= 1 {
		return controller.MaintenanceDowntime
	}
	return controller.MaintenanceRollingRestart
}

// engineSize returns the live cluster's MySQL replica count. Unset (no
// cluster yet, or a zero/negative Size) counts as 1: Sync always sets this
// once the cluster exists, so unset means we cannot confirm HA holds, and
// the no-failover-target case must be assumed rather than the best one.
func engineSize(live *psv1.PerconaServerMySQL) int32 {
	if live == nil || live.Spec.MySQL.Size <= 0 {
		return 1
	}
	return live.Spec.MySQL.Size
}

