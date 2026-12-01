package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
)

const (
	testHomeA = "./test/a"
	testHomeB = "./test/b"
	awsCred   = ".aws/credentials"
	awsConf   = ".aws/config"
)

func TestGetProfileEnv(t *testing.T) {
	var vtests = []struct {
		defValue  string
		profValue string
		expected  string
	}{
		{"def", "prof", "def"},
		{"", "prof", "prof"},
	}
	for _, vt := range vtests {
		env.AWSDefaultProfile = vt.defValue
		env.AWSProfile = vt.profValue
		r := getProfileEnv()
		if r != vt.expected {
			t.Errorf("AWSDefaultProfile=%q,AWSProfile=%q,getProfileEnv() = %q, want %q", vt.defValue, vt.profValue, r, vt.expected)
		}
	}
}

func TestLoadProfileConfigAssumeRole(t *testing.T) {
	const serial = "arn:aws:iam::111111111111:mfa/test-user"
	const role = "arn:aws:iam::999999999999:role/test-role"
	const code = "012345"
	providerErr := errors.New("terminal unavailable")

	for _, tc := range []struct {
		name   string
		serial string
		err    error
	}{
		{name: "with MFA", serial: serial},
		{name: "without MFA"},
		{name: "MFA input failed", serial: serial, err: providerErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.err != nil {
					t.Error("STS was called after a token provider error")
				}
				wantCode := ""
				if tc.serial != "" {
					wantCode = code
				}
				for key, want := range map[string]string{
					"Action": "AssumeRole", "RoleArn": role, "SerialNumber": tc.serial, "TokenCode": wantCode,
				} {
					if got := r.FormValue(key); got != want {
						t.Errorf("STS %s = %q, want %q", key, got, want)
					}
				}
				w.Header().Set("Content-Type", "text/xml")
				fmt.Fprint(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
				  <AssumeRoleResult><Credentials>
				    <AccessKeyId>assumed-key</AccessKeyId><SecretAccessKey>assumed-secret</SecretAccessKey>
				    <SessionToken>assumed-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration>
				  </Credentials></AssumeRoleResult>
				</AssumeRoleResponse>`)
			}))
			defer server.Close()

			dir := t.TempDir()
			configPath := filepath.Join(dir, "config")
			credentialsPath := filepath.Join(dir, "credentials")
			profile := "[profile role]\nregion = us-east-1\nsource_profile = source\nrole_arn = " + role + "\n"
			if tc.serial != "" {
				profile += "mfa_serial = " + tc.serial + "\n"
			}
			if err := os.WriteFile(configPath, []byte(profile), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(credentialsPath, []byte("[source]\naws_access_key_id = test-key\naws_secret_access_key = test-secret\n"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("AWS_CONFIG_FILE", configPath)
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsPath)
			t.Setenv("AWS_ENDPOINT_URL_STS", server.URL)
			t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "false")

			ctx := context.Background()
			calls := 0
			cfg, err := loadProfileConfig(ctx, "role", func() (string, error) {
				calls++
				return code, tc.err
			})
			if err != nil {
				t.Fatal(err)
			}
			cred, err := cfg.Credentials.Retrieve(ctx)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Errorf("retrieve error = %v, want %v", err, tc.err)
				}
			} else if err != nil || cred.SessionToken != "assumed-token" {
				t.Errorf("expected assumed role credentials, got error %v", err)
			}
			wantCalls := 0
			if tc.serial != "" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Errorf("token provider calls = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestSetEnv(t *testing.T) {
	cfg, err := config.LoadDefaultConfig(
		context.TODO(),
		config.WithRegion("region"),
	)
	if err != nil {
		t.Fatal()
	}
	output := aws.Credentials{
		AccessKeyID:     "id",
		SecretAccessKey: "key",
		SessionToken:    "token",
	}
	setEnv(cfg, output)
	if os.Getenv("AWS_PROFILE") != "" {
		t.Error("AWS_PROFILE")
	}
	if os.Getenv("AWS_DEFAULT_PROFILE") != "" {
		t.Error("AWS_DEFAULT_PROFILE")
	}
	if os.Getenv("AWS_ACCESS_KEY_ID") != "id" {
		t.Error("id")
	}
	if os.Getenv("AWS_SECRET_ACCESS_KEY") != "key" {
		t.Error("key")
	}
	if os.Getenv("AWS_SESSION_TOKEN") != "token" {
		t.Error("token")
	}
	if os.Getenv("AWS_REGION") != "region" {
		t.Error("region")
	}
}

func TestEnvExportPrints(t *testing.T) {
	var vtests = []struct {
		setEnvs   []string
		unsetEnvs []string
		expected  []string
	}{
		{
			[]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION"},
			[]string{},
			[]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_REGION"},
		}, {
			[]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"},
			[]string{"AWS_REGION"},
			[]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"},
		},
	}
	for _, vt := range vtests {
		for _, env := range vt.setEnvs {
			os.Setenv(env, env)
		}
		for _, env := range vt.unsetEnvs {
			os.Unsetenv(env)
		}
		var b bytes.Buffer
		envExportPrints(&b)
		expected := ""
		for _, env := range vt.expected {
			expected += fmt.Sprintf("export %s=\"%s\"\n", env, env)
		}
		if b.String() != expected {
			t.Errorf("setEnvs:%q, unsetEnvs:%q, envExportPrint() = %q, want %q", vt.setEnvs, vt.unsetEnvs, b.String(), expected)
		}
	}
}
