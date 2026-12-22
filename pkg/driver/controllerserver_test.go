// (C) Copyright Confidential Containers Contributors
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"testing"

	"github.com/container-storage-interface/spec/lib/go/csi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

func TestCreateVolumeCapacityRanges(t *testing.T) {
	const gib int64 = 1024 * 1024 * 1024

	type testCase struct {
		name          string
		existingCap   int64      // pre-existing volume size in store (0 if testing validation without store hit)
		requiredBytes int64      // req.CapacityRange.RequiredBytes
		limitBytes    int64      // req.CapacityRange.LimitBytes
		wantCode      codes.Code // expected gRPC status code
		wantCapacity  int64      // expected capacity on success
	}

	tests := []testCase{
		{
			name:          "invalid: limit less than required",
			requiredBytes: 10 * gib,
			limitBytes:    5 * gib,
			wantCode:      codes.InvalidArgument,
		},
		{
			name:          "invalid: negative required bytes",
			requiredBytes: -1,
			wantCode:      codes.InvalidArgument,
		},
		{
			name:          "idempotent retry: existing 10GiB satisfies range [1GiB, 20GiB]",
			existingCap:   10 * gib,
			requiredBytes: 1 * gib,
			limitBytes:    20 * gib,
			wantCode:      codes.OK,
			wantCapacity:  10 * gib,
		},
		{
			name:          "idempotent retry: existing 10GiB satisfies exact range [10GiB, 10GiB]",
			existingCap:   10 * gib,
			requiredBytes: 10 * gib,
			limitBytes:    10 * gib,
			wantCode:      codes.OK,
			wantCapacity:  10 * gib,
		},
		{
			name:          "already exists: existing 10GiB volume exceeds requested limit (5GiB)",
			existingCap:   10 * gib,
			requiredBytes: 1 * gib,
			limitBytes:    5 * gib,
			wantCode:      codes.AlreadyExists,
		},
		{
			name:          "already exists: existing 10GiB volume is smaller than required (20GiB)",
			existingCap:   10 * gib,
			requiredBytes: 20 * gib,
			limitBytes:    0,
			wantCode:      codes.AlreadyExists,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CSI_VOLUME_STORE_DIR", dir)
			store := newVolumeStore()

			if tc.existingCap > 0 {
				_ = store.Save(&volumeRecord{
					VolumeID:      "test-pvc",
					Provider:      "ibmcloud",
					CapacityBytes: tc.existingCap,
					Params: map[string]string{
						"cloudProvider": "ibmcloud",
						"region":        "us-south",
						"zone":          "us-south-1",
					},
				})
			}

			cs := &controllerServer{store: store}
			req := &csi.CreateVolumeRequest{
				Name: "test-pvc",
				VolumeCapabilities: []*csi.VolumeCapability{
					{
						AccessType: &csi.VolumeCapability_Mount{
							Mount: &csi.VolumeCapability_MountVolume{},
						},
						AccessMode: &csi.VolumeCapability_AccessMode{
							Mode: csi.VolumeCapability_AccessMode_SINGLE_NODE_WRITER,
						},
					},
				},
				CapacityRange: &csi.CapacityRange{
					RequiredBytes: tc.requiredBytes,
					LimitBytes:    tc.limitBytes,
				},
				Parameters: map[string]string{
					"cloudProvider": "ibmcloud",
					"region":        "us-south",
					"zone":          "us-south-1",
				},
			}

			resp, err := cs.CreateVolume(context.Background(), req)
			if gotCode := status.Code(err); gotCode != tc.wantCode {
				t.Fatalf("CreateVolume() status code = %v (%v), want %v", gotCode, err, tc.wantCode)
			}

			if tc.wantCode == codes.OK {
				if resp == nil || resp.GetVolume() == nil {
					t.Fatal("expected non-nil volume response")
				}
				if gotCap := resp.GetVolume().GetCapacityBytes(); gotCap != tc.wantCapacity {
					t.Fatalf("response CapacityBytes = %d, want %d", gotCap, tc.wantCapacity)
				}
			}
		})
	}
}
