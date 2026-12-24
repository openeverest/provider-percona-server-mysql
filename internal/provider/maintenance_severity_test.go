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
	"testing"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
)

func clusterWithEngineSize(size int32) *psv1.PerconaServerMySQL {
	cluster := &psv1.PerconaServerMySQL{}
	cluster.Spec.MySQL.Size = size
	return cluster
}

func TestEngineRestartSeverity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		live    *psv1.PerconaServerMySQL
		wantSev corev1alpha1.MaintenanceSeverity
	}{
		{name: "no cluster yet is treated as a single replica", live: nil, wantSev: corev1alpha1.MaintenanceDowntime},
		{name: "single replica has no failover target", live: clusterWithEngineSize(1), wantSev: corev1alpha1.MaintenanceDowntime},
		{name: "zero size has no failover target", live: clusterWithEngineSize(0), wantSev: corev1alpha1.MaintenanceDowntime},
		{name: "two replicas can fail over", live: clusterWithEngineSize(2), wantSev: corev1alpha1.MaintenanceRollingRestart},
		{name: "three replicas can fail over", live: clusterWithEngineSize(3), wantSev: corev1alpha1.MaintenanceRollingRestart},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := engineRestartSeverity(tt.live)
			assert.Equal(t, tt.wantSev, got)
		})
	}
}

