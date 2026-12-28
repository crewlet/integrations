package main

import (
	"slices"
	"testing"

	"github.com/crewlet/integrations/modules/apple_ads/apple"
)

const client = `
  @GET("campaigns/{id}")
  Call<CampaignResponse> campaignsIdGet(
    @retrofit2.http.Header("X-Ap-Context") String xApContext, @retrofit2.http.Path("id") Long id
  );

  @retrofit2.http.Multipart
  @POST("assets/upload")
  Call<AssetResponse> uploadAsset(
    @retrofit2.http.Part MultipartBody.Part _file
  );
`

func TestEveryDifferenceIsFound(t *testing.T) {
	theirs, err := readClient(client)
	if err != nil {
		t.Fatal(err)
	}
	same := []apple.Operation{{ID: "campaignsIdGet", Method: "GET", Path: "/v1/campaigns/{id}"}, {ID: "uploadAsset", Method: "POST", Path: "/v1/assets/upload"}}
	if all := differ(theirs, same); len(all) != 0 {
		t.Errorf("a table that is the client's differs in %q", all)
	}
	old := []apple.Operation{{ID: "getCampaign", Method: "GET", Path: "/v1/campaigns/{id}"}, {ID: "campaignsIdDelete", Method: "DELETE", Path: "/v1/campaigns/{id}"}}
	want := []string{"gone: DELETE /v1/campaigns/{id} (campaignsIdDelete)", "new: POST /v1/assets/upload (uploadAsset)",
		"renamed: GET /v1/campaigns/{id} is campaignsIdGet, and the table has getCampaign"}
	if all := differ(theirs, old); !slices.Equal(all, want) {
		t.Errorf("another table differs in %q", all)
	}
	if _, err = readClient("interface AppleAdsApi {}"); err == nil {
		t.Error("a file without operations is taken for a client")
	}
}
