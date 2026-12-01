// dmdemo proves real E2EE (Olm) over the live MokiBox relay using the
// marketplace contact grant (buyer and seller do NOT mutually follow).
// Env: BUYER_TOKEN, SELLER_TOKEN, BUYER_ID, SELLER_ID, API_BASE.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	dm "github.com/pratamaWahyuadi/mokibox/clients/dm"
)

func mustService(baseURL, token, dir string) *dm.Service {
	keyVal, err := dm.GeneratePickleKey()
	if err != nil {
		panic(err)
	}
	key, err := dm.ParsePickleKey(keyVal)
	if err != nil {
		panic(err)
	}
	client, err := dm.NewClient(baseURL, token)
	if err != nil {
		panic(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		panic(err)
	}
	svc, err := dm.NewService(client, dm.NewStore(filepath.Join(dir, "state.json")), dm.NewTrust(filepath.Join(dir, "trust.json")), key)
	if err != nil {
		panic(err)
	}
	return svc
}

func main() {
	ctx := context.Background()
	base := os.Getenv("API_BASE")
	buyerTok := os.Getenv("BUYER_TOKEN")
	sellerTok := os.Getenv("SELLER_TOKEN")
	buyerID := os.Getenv("BUYER_ID")
	sellerID := os.Getenv("SELLER_ID")
	if base == "" || buyerTok == "" || sellerTok == "" || buyerID == "" || sellerID == "" {
		fmt.Println("API_BASE, BUYER_TOKEN, SELLER_TOKEN, BUYER_ID, SELLER_ID required")
		os.Exit(1)
	}
	buyer := mustService(base, buyerTok, "/tmp/dm/buyer")
	seller := mustService(base, sellerTok, "/tmp/dm/seller")

	for _, s := range []struct {
		name string
		svc  *dm.Service
		id   string
	}{{"buyer", buyer, buyerID}, {"seller", seller, sellerID}} {
		if _, _, err := s.svc.Init(s.id); err != nil {
			panic(fmt.Sprintf("%s Init: %v", s.name, err))
		}
		if _, err := s.svc.Register(ctx); err != nil {
			panic(fmt.Sprintf("%s Register: %v", s.name, err))
		}
		if _, err := s.svc.UploadKeys(ctx, 4); err != nil {
			panic(fmt.Sprintf("%s UploadKeys: %v", s.name, err))
		}
		fmt.Println(s.name, "registered + keys uploaded")
	}

	// Fingerprint verification (TOFU) both directions.
	bInfo, err := buyer.PeerInfo(ctx, sellerID)
	if err != nil {
		panic(fmt.Sprintf("buyer PeerInfo(seller): %v", err))
	}
	if _, err := buyer.Verify(ctx, sellerID, bInfo.DeviceID, bInfo.FormattedFingerprint); err != nil {
		panic(fmt.Sprintf("buyer Verify(seller): %v", err))
	}
	sInfo, err := seller.PeerInfo(ctx, buyerID)
	if err != nil {
		panic(fmt.Sprintf("seller PeerInfo(buyer): %v", err))
	}
	if _, err := seller.Verify(ctx, buyerID, sInfo.DeviceID, sInfo.FormattedFingerprint); err != nil {
		panic(fmt.Sprintf("seller Verify(buyer): %v", err))
	}
	fmt.Println("fingerprints verified (no mutual follow; marketplace grant)")

	secret := "Halo penjual, kamera masih ada? (pesan rahasia E2EE)"
	if _, err := buyer.Send(ctx, sellerID, secret, ""); err != nil {
		panic(fmt.Sprintf("buyer Send: %v", err))
	}
	fmt.Println("buyer sent ciphertext via relay")

	received, err := seller.Receive(ctx, 10)
	if err != nil {
		panic(fmt.Sprintf("seller Receive: %v", err))
	}
	if len(received) != 1 {
		panic(fmt.Sprintf("expected 1 message, got %d", len(received)))
	}
	got := string(received[0].Plaintext)
	fmt.Printf("seller decrypted plaintext: %q\n", got)
	if got != secret {
		panic("plaintext mismatch")
	}
	fmt.Println("DMDEMO_OK")
}
