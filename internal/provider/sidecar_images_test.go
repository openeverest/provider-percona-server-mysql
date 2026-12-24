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
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestGatedSidecarImage(t *testing.T) {
	t.Parallel()

	t.Run("nothing running applies the desired image directly", func(t *testing.T) {
		t.Parallel()
		c := testContext(t, nil)
		got := gatedSidecarImage(c, controller.MaintenanceDowntime, "mysqld_exporter", "", "new/image:v2")
		assert.Equal(t, "new/image:v2", got)
		assert.Empty(t, c.GetPendingMaintenance())
	})

	t.Run("no desired image resolved is a no-op", func(t *testing.T) {
		t.Parallel()
		c := testContext(t, nil)
		got := gatedSidecarImage(c, controller.MaintenanceDowntime, "mysqld_exporter", "old/image:v1", "")
		assert.Empty(t, got)
		assert.Empty(t, c.GetPendingMaintenance())
	})

	t.Run("unchanged image is a no-op", func(t *testing.T) {
		t.Parallel()
		c := testContext(t, nil)
		got := gatedSidecarImage(c, controller.MaintenanceDowntime, "mysqld_exporter", "same/image:v1", "same/image:v1")
		assert.Equal(t, "same/image:v1", got)
		assert.Empty(t, c.GetPendingMaintenance())
	})

	t.Run("a differing live image is held awaiting approval", func(t *testing.T) {
		t.Parallel()
		c := testContext(t, nil)
		got := gatedSidecarImage(c, controller.MaintenanceRollingRestart, "mysqld_exporter", "old/image:v1", "new/image:v2")
		assert.Equal(t, "old/image:v1", got, "the live image is kept until approved")
		require.Len(t, c.GetPendingMaintenance(), 1)
		held := c.GetPendingMaintenance()[0]
		assert.Equal(t, "mysqld_exporter-image-new/image:v2", held.ApprovalToken)
		assert.Equal(t, controller.MaintenanceRollingRestart, held.Severity)
		assert.Equal(t, "update the mysqld_exporter image to new/image:v2", held.Description)
	})

	t.Run("an approved token applies the desired image", func(t *testing.T) {
		t.Parallel()
		c := testContext(t, nil)
		c.Instance().Spec.Maintenance = &corev1alpha1.MaintenanceSpec{Approved: "mysqld_exporter-image-new/image:v2"}
		got := gatedSidecarImage(c, controller.MaintenanceRollingRestart, "mysqld_exporter", "old/image:v1", "new/image:v2")
		assert.Equal(t, "new/image:v2", got)
		assert.Empty(t, c.GetPendingMaintenance())
	})
}

func TestExistingContainerImage(t *testing.T) {
	t.Parallel()

	containers := []corev1.Container{
		{Name: "mysql", Image: "percona/percona-server:8.4.10-10.1"},
		{Name: mysqldExporterContainerName, Image: "prom/mysqld-exporter:v0.19.0"},
	}

	assert.Equal(t, "prom/mysqld-exporter:v0.19.0", existingContainerImage(containers, mysqldExporterContainerName))
	assert.Empty(t, existingContainerImage(containers, "does-not-exist"))
	assert.Empty(t, existingContainerImage(nil, mysqldExporterContainerName))
}
