// s3init creates the local demo bucket + CORS and verifies presigned PUT/GET
// round-trips against the S3-compatible store (RustFS). Run from the host with
// R2_* env pointing at the reachable endpoint.
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscfg "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func main() {
	ctx := context.Background()
	endpoint := os.Getenv("R2_ENDPOINT")
	bucket := os.Getenv("R2_BUCKET")
	ak := os.Getenv("R2_ACCESS_KEY_ID")
	sk := os.Getenv("R2_SECRET_ACCESS_KEY")
	if endpoint == "" || bucket == "" || ak == "" || sk == "" {
		fmt.Println("R2_ENDPOINT, R2_BUCKET, R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY required")
		os.Exit(1)
	}
	cfg, err := awscfg.LoadDefaultConfig(ctx,
		awscfg.WithRegion("auto"),
		awscfg.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(ak, sk, "")),
	)
	if err != nil {
		panic(err)
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(endpoint)
		o.UsePathStyle = true
	})

	// Create bucket (idempotent).
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		fmt.Println("CreateBucket (may already exist):", err)
	} else {
		fmt.Println("bucket created:", bucket)
	}

	// CORS for browser presigned PUT/GET from the demo origin.
	_, err = client.PutBucketCors(ctx, &s3.PutBucketCorsInput{
		Bucket: aws.String(bucket),
		CORSConfiguration: &s3types.CORSConfiguration{
			CORSRules: []s3types.CORSRule{{
				AllowedOrigins: []string{"https://api.mokibox.my.id", "http://localhost"},
				AllowedMethods: []string{"GET", "PUT", "HEAD", "POST", "DELETE"},
				AllowedHeaders: []string{"*"},
				ExposeHeaders:  []string{"ETag", "Content-Length"},
				MaxAgeSeconds:  aws.Int32(3000),
			}},
		},
	})
	if err != nil {
		fmt.Println("PutBucketCors:", err)
	} else {
		fmt.Println("CORS set")
	}

	// Verify server-side PutObject + presigned GET + presigned PUT + HeadObject.
	key := "marketplace/smoke/s3init.txt"
	if _, err := client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key),
		Body: bytes.NewReader([]byte("hello-s3")), ContentType: aws.String("text/plain"),
	}); err != nil {
		panic(fmt.Sprintf("PutObject: %v", err))
	}
	fmt.Println("PutObject OK")

	presigner := s3.NewPresignClient(client)
	getURL, err := presigner.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket), Key: aws.String(key),
	}, s3.WithPresignExpires(5*time.Minute))
	if err != nil {
		panic(err)
	}
	resp, err := http.Get(getURL.URL)
	if err != nil {
		panic(fmt.Sprintf("presigned GET request: %v", err))
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	fmt.Printf("presigned GET status=%d body=%q\n", resp.StatusCode, string(body))
	if resp.StatusCode != 200 || string(body) != "hello-s3" {
		panic("presigned GET mismatch")
	}

	putURL, err := presigner.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("marketplace/smoke/put.txt"),
		ContentType: aws.String("text/plain"),
	}, s3.WithPresignExpires(5*time.Minute))
	if err != nil {
		panic(err)
	}
	req, _ := http.NewRequest(http.MethodPut, putURL.URL, bytes.NewReader([]byte("via-presign")))
	req.Header.Set("Content-Type", "text/plain")
	presp, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(fmt.Sprintf("presigned PUT request: %v", err))
	}
	presp.Body.Close()
	fmt.Println("presigned PUT status=", presp.StatusCode)
	if presp.StatusCode != 200 {
		panic("presigned PUT failed")
	}

	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("marketplace/smoke/put.txt"),
	})
	if err != nil {
		panic(fmt.Sprintf("HeadObject: %v", err))
	}
	fmt.Println("HeadObject size=", aws.ToInt64(head.ContentLength))
	fmt.Println("S3INIT_OK")
}
