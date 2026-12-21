package helm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// helm3Record is revision 3 of release demo as Helm v3.22.2's own storage
// driver wrote it, including the empty strings it stores for unset times.
const helm3Record = "H4sIAAAAAAAC/3RSTW/cIBT8K9ac8YbdbXvgVuUWqad+HFpH0Yt5ttFiQIAtRSv/9wp7PxpVucFomDfzhjMcjQwFzaOHgHGdhzqjMzHlF83B+jfWUDjIw5daHmv56YfcKymVlL8hYOlj2uc7TbPlvBLWS2qjCdl4B4WfoY+kuWr9GAoJAilTntJq6iIs4HzmAn21tuq911gE2oFiLm5HzqQpUzm/zzNzTNuc/e6wO0KAgvl1A+fDioQ7ctjJnSzi1rcnKDdZK5B5DJZWAxswk53K7YzIwZqWHv3kMtReIFMPhaKQ2oFHuj7pjL2+L9a960z/v8BxERjJmY5ThkJd1427O1bVvG/cyTitqsdV4RuFxl3jq8ZVVcmvqhK/3oY0DgKD96cE9ee2n9H0kdZtFzkoPPlXCATKw2V7D7fUDxfy7o1Gi3cGNy9P/nWdwjO7XMYgRK6nrVk8X75JnFwJnDLFzPqF8vYdrsXfkTBQKh6/T23LrFljWZ7/6fIo1hQpULtV3dFkM5a/AwBJLy3ZzQIAAA=="

func helm3ReleaseSecret() *corev1.Secret {
	return &corev1.Secret{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "sh.helm.release.v1.demo.v3", Namespace: "default",
			Labels: map[string]string{"name": "demo", "owner": "helm", "status": "deployed", "version": "3"},
		},
		Type: releaseSecretType,
		Data: map[string][]byte{"release": []byte(helm3Record)},
	}
}

// Releases installed with Helm v3 must keep showing in the release table.
func TestSecretStorageRecordReadsAHelm3Release(t *testing.T) {
	record, ok := SecretStorageRecord(helm3ReleaseSecret())
	require.True(t, ok)
	require.Equal(t, "demo", record.Release)
	require.NotNil(t, record.Revision)
	require.Equal(t, 3, record.Revision.Version)

	rel := record.Revision.Release
	require.NotNil(t, rel, "the stored release decodes")
	require.Equal(t, "demo", rel.Chart.Metadata.Name)
	require.Equal(t, "1.2.3", rel.Chart.Metadata.Version)
	require.Equal(t, "2.0.0", rel.Chart.Metadata.AppVersion)
	require.Equal(t, "deployed", rel.Info.Status.String())
	require.True(t, rel.Info.LastDeployed.Equal(time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)))
}
