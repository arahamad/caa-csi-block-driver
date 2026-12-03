// (C) Copyright Confidential Containers Contributors
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	_ "github.com/confidential-devhub/caa-csi-block-driver/pkg/provider/libvirt"
)

func TestDeleteProviderParams(t *testing.T) {
	rec := &volumeRecord{
		Path: "r006-native-volume-id",
		Params: map[string]string{
			"cloudProvider":     "ibmcloud",
			"cloud-volume-path": "stale-id",
		},
	}

	params := deleteProviderParams(rec)
	if got := params["cloud-volume-path"]; got != rec.Path {
		t.Fatalf("cloud-volume-path = %q, want %q", got, rec.Path)
	}
	if got := rec.Params["cloud-volume-path"]; got != "stale-id" {
		t.Fatalf("stored params were mutated: cloud-volume-path = %q", got)
	}
}

func TestDeleteProviderParamsWithoutPath(t *testing.T) {
	rec := &volumeRecord{
		Params: map[string]string{"cloudProvider": "ibmcloud"},
	}

	params := deleteProviderParams(rec)
	if _, ok := params["cloud-volume-path"]; ok {
		t.Fatal("cloud-volume-path should not be added when the stored path is empty")
	}
}

func TestCreateSnapshotValidation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CSI_VOLUME_STORE_DIR", dir)
	t.Setenv("CSI_CLOUD_PROVIDER", "")
	t.Setenv("CSI_BOOTSTRAP_PARAMS_FILE", "")

	cs := &controllerServer{
		store: newVolumeStore(),
	}

	// Missing source volume ID
	_, err := cs.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
		Name: "snap-1",
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for missing source volume, got %v", err)
	}

	// Missing snapshot name
	_, err = cs.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
		SourceVolumeId: "pvc-1",
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for missing snapshot name, got %v", err)
	}

	// Source volume not found and no provider params
	_, err = cs.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
		SourceVolumeId: "pvc-missing",
		Name:           "snap-1",
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for non-existent volume, got %v", err)
	}

	// Same with bootstrap params for a provider other than IBM Cloud.
	t.Setenv("CSI_CLOUD_PROVIDER", "libvirt")
	t.Setenv("CSI_LIBVIRT_VOLUME_PATH", t.TempDir())
	_, err = cs.CreateSnapshot(context.Background(), &csi.CreateSnapshotRequest{
		SourceVolumeId: "pvc-missing",
		Name:           "snap-1",
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for non-existent libvirt volume, got %v", err)
	}
}

// A retried CreateVolume is answered from the saved record and must still
// return the cloud volume ID, as the first response does.
func TestCreateVolumeRetryReturnsCloudVolumeID(t *testing.T) {
	t.Setenv("CSI_VOLUME_STORE_DIR", t.TempDir())
	cs := &controllerServer{store: newVolumeStore()}
	if err := cs.store.Save(&volumeRecord{
		VolumeID:      "pvc-1",
		Provider:      "ibmcloud",
		Path:          "r006-native",
		CapacityBytes: 1073741824,
		Params:        map[string]string{"cloudProvider": "ibmcloud"},
	}); err != nil {
		t.Fatal(err)
	}
	resp, err := cs.CreateVolume(context.Background(), &csi.CreateVolumeRequest{
		Name: "pvc-1",
		VolumeCapabilities: []*csi.VolumeCapability{{
			AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}},
			AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
		}},
		Parameters: map[string]string{"cloudProvider": "ibmcloud"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetVolume().GetVolumeContext()["cloud-volume-path"]; got != "r006-native" {
		t.Fatalf("cloud-volume-path = %q, want r006-native", got)
	}
}

// A retried restore or clone must return its content source, or the
// provisioner treats the new volume as failed and deletes it.
func TestCreateVolumeRetryReturnsContentSource(t *testing.T) {
	sources := map[string]*csi.VolumeContentSource{
		"restore": {Type: &csi.VolumeContentSource_Snapshot{
			Snapshot: &csi.VolumeContentSource_SnapshotSource{SnapshotId: "snap-1"}}},
		"clone": {Type: &csi.VolumeContentSource_Volume{
			Volume: &csi.VolumeContentSource_VolumeSource{VolumeId: "pvc-src"}}},
	}
	for name, src := range sources {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CSI_VOLUME_STORE_DIR", t.TempDir())
			cs := &controllerServer{store: newVolumeStore()}
			if err := cs.store.Save(&volumeRecord{
				VolumeID:      "pvc-1",
				Provider:      "ibmcloud",
				Path:          "r006-native",
				CapacityBytes: 1073741824,
				Params:        map[string]string{"cloudProvider": "ibmcloud"},
			}); err != nil {
				t.Fatal(err)
			}
			resp, err := cs.CreateVolume(context.Background(), &csi.CreateVolumeRequest{
				Name: "pvc-1",
				VolumeCapabilities: []*csi.VolumeCapability{{
					AccessType: &csi.VolumeCapability_Mount{Mount: &csi.VolumeCapability_MountVolume{}},
					AccessMode: &csi.VolumeCapability_AccessMode{Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER},
				}},
				Parameters:          map[string]string{"cloudProvider": "ibmcloud"},
				VolumeContentSource: src,
			})
			if err != nil {
				t.Fatal(err)
			}
			got := resp.GetVolume().GetContentSource()
			if got.GetSnapshot().GetSnapshotId() != src.GetSnapshot().GetSnapshotId() ||
				got.GetVolume().GetVolumeId() != src.GetVolume().GetVolumeId() ||
				(got.GetSnapshot() == nil) != (src.GetSnapshot() == nil) {
				t.Fatalf("content source = %v, want %v", got, src)
			}
		})
	}
}
