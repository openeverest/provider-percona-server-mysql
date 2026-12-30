package provider

import (
	"context"
	"testing"

	psv1 "github.com/percona/percona-server-mysql-operator/api/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	oecorev1 "github.com/openeverest/openeverest/api/v2/core/v1"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
)

const credentialsTestInstance = "my-ps"

func credentialsContext(t *testing.T, objs ...client.Object) *controller.Context {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, oecorev1.AddToScheme(scheme))
	require.NoError(t, psv1.AddToScheme(scheme))
	require.NoError(t, corev1.AddToScheme(scheme))
	in := &oecorev1.Instance{ObjectMeta: metav1.ObjectMeta{Name: credentialsTestInstance, Namespace: "db"}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, in)...).Build()
	return controller.NewContext(context.Background(), cl, in, "percona-server-mysql")
}

func credentialsTestSecret(name, password string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "db"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"root": []byte(password), "operator": []byte("op")},
	}
}

func credentialsTestCluster(users string) *psv1.PerconaServerMySQL {
	return &psv1.PerconaServerMySQL{
		ObjectMeta: metav1.ObjectMeta{Name: credentialsTestInstance, Namespace: "db"},
		Spec:       psv1.PerconaServerMySQLSpec{SecretsName: users},
	}
}

func TestCredentialsSecretNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "my-ps-credentials", credentialsSecret("my-ps"))
	assert.Equal(t, "my-ps-secrets", legacyUsersSecretName("my-ps"))
	assert.Equal(t, "custom", readsUsersSecret(credentialsTestCluster("custom")))
	assert.Equal(t, "my-ps-secrets", readsUsersSecret(credentialsTestCluster("")),
		"a cluster that names no Secret reads the operator's default")
}

func TestMoveUsersSecret(t *testing.T) {
	t.Parallel()
	target := credentialsSecret(credentialsTestInstance)
	legacy := legacyUsersSecretName(credentialsTestInstance)

	for name, tc := range map[string]struct {
		objs []client.Object
		// password is what target holds after the move, "" when it doesn't
		// exist.
		password string
		wantErr  string
	}{
		"a new Instance: the operator generates the Secret": {},
		"a cluster of an earlier release, reading <name>-secrets: copied": {
			objs:     []client.Object{credentialsTestCluster(legacy), credentialsTestSecret(legacy, "old")},
			password: "old",
		},
		"the copy exists with the same credentials": {
			objs: []client.Object{
				credentialsTestCluster(legacy), credentialsTestSecret(legacy, "old"), credentialsTestSecret(target, "old"),
			},
			password: "old",
		},
		"the copy holds other credentials: Sync fails rather than change the passwords": {
			objs: []client.Object{
				credentialsTestCluster(legacy), credentialsTestSecret(legacy, "old"), credentialsTestSecret(target, "other"),
			},
			password: "other",
			wantErr:  `users Secret "my-ps-credentials" holds other credentials than "my-ps-secrets"`,
		},
		"the cluster already reads <name>-credentials": {
			objs:     []client.Object{credentialsTestCluster(target), credentialsTestSecret(target, "v2"), credentialsTestSecret(legacy, "old")},
			password: "v2",
		},
		"the cluster reads a Secret that is gone: nothing to copy": {
			objs: []client.Object{credentialsTestCluster(legacy)},
		},
		"no cluster, retained volumes: the retained legacy Secret is reused": {
			objs:     []client.Object{credentialsTestSecret(legacy, "retained")},
			password: "retained",
		},
		"no cluster, and <name>-credentials exists: it wins": {
			objs:     []client.Object{credentialsTestSecret(legacy, "retained"), credentialsTestSecret(target, "v2")},
			password: "v2",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := credentialsContext(t, tc.objs...)
			err := moveUsersSecret(c, target)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
			} else {
				require.NoError(t, err)
			}
			got := &corev1.Secret{}
			err = c.Get(got, target)
			if tc.password == "" {
				assert.True(t, apierrors.IsNotFound(err), "%s is not created: %v", target, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.password, string(got.Data["root"]))
			assert.Equal(t, corev1.SecretTypeOpaque, got.Type)
			assert.Empty(t, got.OwnerReferences, "the credentials outlive an Instance whose volumes are kept")
			if tc.wantErr == "" {
				require.NoError(t, moveUsersSecret(c, target), "a second Sync changes nothing")
			}
		})
	}
}

func TestMoveUsersSecretIgnoresThePMMToken(t *testing.T) {
	t.Parallel()
	legacy := legacyUsersSecretName(credentialsTestInstance)
	target := credentialsSecret(credentialsTestInstance)
	withToken := credentialsTestSecret(legacy, "old")
	withToken.Data[pmmServerTokenKey] = []byte("token")
	c := credentialsContext(t, credentialsTestCluster(legacy), withToken, credentialsTestSecret(target, "old"))
	require.NoError(t, moveUsersSecret(c, target), "Sync sets the token on the Secret it reads")
}
