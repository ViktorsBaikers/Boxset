package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type acquisitionFake struct {
	fakeService
	scope   library.AcquisitionScope
	err     error
	custody string
}

func (f *acquisitionFake) Acquisition(context.Context, string, string) (library.AcquisitionScope, error) {
	return f.scope, f.err
}
func (f *acquisitionFake) Admit(context.Context, int64, int64, int64, string, string) error {
	return f.err
}
func (f *acquisitionFake) Custody(_ context.Context, _, _ int64, _, _, state string) error {
	f.custody = state
	return f.err
}

func TestAcquisition(t *testing.T) {
	fake := &acquisitionFake{scope: library.AcquisitionScope{ID: 3, ClientID: "cinema", ReleaseKey: "rel-1", Slots: []library.SlotID{1, 2}}}
	h := &handlers{svc: fake}
	out, err := h.acquisitionScope(t.Context(), &struct{ Body AcquisitionInput }{Body: AcquisitionInput{ClientID: "cinema", ReleaseKey: "rel-1"}})
	if err != nil || out.Body.ID != 3 || len(out.Body.Slots) != 2 || out.Body.Slots[1] != 2 {
		t.Fatalf("acquisition = %+v, %v", out, err)
	}

	fake.err = library.ErrNotFound
	_, err = h.acquisitionScope(t.Context(), &struct{ Body AcquisitionInput }{Body: AcquisitionInput{ClientID: "cinema", ReleaseKey: "gone"}})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "acquisition_not_found" {
		t.Fatalf("missing = %v", err)
	}
}

func TestMemberAdmission(t *testing.T) {
	fake := &acquisitionFake{}
	h := &handlers{svc: fake}
	in := AdmissionInput{SelectedWorkID: 7, SlotID: 1, ObservationID: 2, Decision: "admitted"}
	if _, err := h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in}); err != nil {
		t.Fatal(err)
	}
	fake.err = grab.ErrMemberNotFound
	_, err := h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "member_not_found" {
		t.Fatalf("missing member = %v", err)
	}
	fake.err = grab.ErrInvalidRequest
	_, err = h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in})
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid = %v", err)
	}
	fake.err = nil
	if _, err := h.custodyMember(t.Context(), &struct{ Body CustodyInput }{Body: CustodyInput{SelectedWorkID: 7, SlotID: 1, State: "imported"}}); err != nil {
		t.Fatal(err)
	}
	if fake.custody != "imported" {
		t.Fatalf("custody = %q", fake.custody)
	}
	fake.err = grab.ErrMemberNotFound
	_, err = h.custodyMember(t.Context(), &struct{ Body CustodyInput }{Body: CustodyInput{SelectedWorkID: 7, SlotID: 99, State: "held"}})
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "member_not_found" {
		t.Fatalf("missing custody member = %v", err)
	}
}
