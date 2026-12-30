package provider

import (
	"fmt"
	"maps"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

// credentialsSecret is the Secret the operator reads the database users'
// credentials from: <instance>-credentials.
func credentialsSecret(instance string) string {
	return instance + "-credentials"
}

// legacyUsersSecretName is the users Secret of releases before
// credentialsSecret: <instance>-secrets, the operator's default.
func legacyUsersSecretName(instance string) string {
	return instance + "-secrets"
}

// readsUsersSecret returns the users Secret the cluster reads: the one it
// names, or the operator's default.
func readsUsersSecret(cluster *psv1.PerconaServerMySQL) string {
	if cluster.Spec.SecretsName != "" {
		return cluster.Spec.SecretsName
	}
	return legacyUsersSecretName(cluster.Name)
}

// moveUsersSecret copies the users Secret the cluster reads to target, the
// Secret Sync has the operator read, before Sync repoints the cluster at
// it. Without the copy the operator would find no Secret, generate new
// passwords and set them on the database users.
//
// The cluster reads another Secret when a release before
// credentialsSecret created it: <instance>-secrets. A new Instance whose
// cluster was deleted with its volumes retained has no custom resource: it
// reuses the retained <instance>-secrets, as those releases did.
//
// It never overwrites target: when target already holds other credentials,
// Sync fails rather than change the passwords. The PMM server token is left
// out of the comparison: Sync sets it on target.
func moveUsersSecret(c *controller.Context, target string) error {
	live := &psv1.PerconaServerMySQL{}
	source := legacyUsersSecretName(c.Name())
	err := c.Get(live, c.Name())
	switch {
	case err == nil:
		source = readsUsersSecret(live)
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("get PerconaServerMySQL: %w", err)
	}
	clusterExists := err == nil
	if source == target {
		return nil
	}

	from := &corev1.Secret{}
	if err := c.Get(from, source); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("get users Secret %q: %w", source, err)
	}
	to := &corev1.Secret{}
	err = c.Get(to, target)
	if apierrors.IsNotFound(err) {
		return copyUsersSecret(c, from, target)
	}
	if err != nil {
		return fmt.Errorf("get users Secret %q: %w", target, err)
	}
	if !clusterExists || sameUsers(from.Data, to.Data) {
		return nil
	}
	return fmt.Errorf("users Secret %q holds other credentials than %q, which the cluster reads: "+
		"Sync would change the database users' passwords; make the two equal, or delete %q to have it copied", target, source, target)
}

// copyUsersSecret creates the Secret name with the data and type of from.
// It carries no owner reference, as the users Secret the operator
// generates: the credentials outlive an Instance whose volumes are kept.
func copyUsersSecret(c *controller.Context, from *corev1.Secret, name string) error {
	to := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: c.Namespace(),
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "everest",
				"app.kubernetes.io/instance":   c.Name(),
			},
		},
		Type: from.Type,
		Data: from.Data,
	}
	if err := c.Client().Create(c.Context(), to); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("copy users Secret %q to %q: %w", from.Name, name, err)
	}
	return nil
}

// sameUsers reports whether a and b hold the same credentials, leaving out
// the PMM server token.
func sameUsers(a, b map[string][]byte) bool {
	without := func(m map[string][]byte) map[string][]byte {
		m = maps.Clone(m)
		delete(m, pmmServerTokenKey)
		return m
	}
	return maps.EqualFunc(without(a), without(b), func(x, y []byte) bool { return string(x) == string(y) })
}
