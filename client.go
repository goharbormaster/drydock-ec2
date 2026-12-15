package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	model "github.com/goharbormaster/harbormaster/pkg/plugins"
)

// EC2Client is the hand-rolled EC2 Query API client (form POST +
// SigV4, XML responses) — no AWS SDK dependency.
type EC2Client struct {
	endpoint  string
	region    string
	accessKey string
	secretKey string
	token     string

	conn       map[string]string
	additional map[string]string
	settings   map[string]string

	httpClient *http.Client
	now        func() time.Time
}

func (c *EC2Client) Init(config model.PluginConfig) error {
	c.conn = config.Conn
	c.additional = config.Additional
	c.settings = config.Settings
	c.region = strings.TrimSpace(c.conn["region"])
	c.accessKey = strings.TrimSpace(c.conn["accessKeyId"])
	c.secretKey = strings.TrimSpace(c.conn["secretAccessKey"])
	c.token = strings.TrimSpace(c.conn["sessionToken"])
	if c.region == "" {
		return fmt.Errorf("ec2: conn.region is required")
	}
	if c.accessKey == "" {
		return fmt.Errorf("ec2: conn.accessKeyId is required")
	}
	if c.secretKey == "" {
		return fmt.Errorf("ec2: conn.secretAccessKey is required")
	}
	c.endpoint = strings.TrimRight(strings.TrimSpace(c.conn["endpoint"]), "/")
	if c.endpoint == "" {
		c.endpoint = "https://ec2." + c.region + ".amazonaws.com"
	}
	if c.httpClient == nil {
		c.httpClient = &http.Client{}
	}
	if c.now == nil {
		c.now = time.Now
	}
	return nil
}

func (c *EC2Client) settingSeconds(key string, def time.Duration) time.Duration {
	raw := strings.TrimSpace(c.settings[key])
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return time.Duration(n) * time.Second
}

func (c *EC2Client) opTimeout() time.Duration {
	return c.settingSeconds("operationTimeoutSeconds", defaultOperationTimeout)
}

func (c *EC2Client) ipTimeout() time.Duration {
	return c.settingSeconds("ipLookupTimeoutSeconds", defaultIPLookupTimeout)
}

func (c *EC2Client) pollInterval() time.Duration {
	return c.settingSeconds("ipPollIntervalSeconds", defaultIPPollInterval)
}

type ec2APIError struct {
	Code    string
	Message string
}

func (e *ec2APIError) Error() string { return fmt.Sprintf("EC2 %s: %s", e.Code, e.Message) }

type ec2ErrorResponse struct {
	Errors []struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	} `xml:"Errors>Error"`
}

const ec2APIVersion = "2016-11-15"
const ec2ContentType = "application/x-www-form-urlencoded; charset=utf-8"

// doEC2 issues one signed EC2 Query API call and XML-decodes the
// response into out (may be nil). EC2 error documents become
// *ec2APIError values.
func (c *EC2Client) doEC2(ctx context.Context, action string, params url.Values, out any) error {
	if params == nil {
		params = url.Values{}
	}
	params.Set("Action", action)
	params.Set("Version", ec2APIVersion)
	body := params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ec2ContentType)
	c.sign(req, body)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var eresp ec2ErrorResponse
		if xerr := xml.Unmarshal(data, &eresp); xerr == nil && len(eresp.Errors) > 0 {
			return &ec2APIError{Code: eresp.Errors[0].Code, Message: eresp.Errors[0].Message}
		}
		return fmt.Errorf("EC2 %s: HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		if err := xml.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decoding %s response: %w", action, err)
		}
	}
	return nil
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data string) []byte {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(data))
	return m.Sum(nil)
}

// sign applies SigV4 (service "ec2") to req for the given body.
func (c *EC2Client) sign(req *http.Request, body string) {
	now := c.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	date := now.Format("20060102")

	signedHeaders := []string{"content-type", "host", "x-amz-date"}
	if c.token != "" {
		signedHeaders = append(signedHeaders, "x-amz-security-token")
	}
	sort.Strings(signedHeaders)

	headerValue := func(name string) string {
		switch name {
		case "content-type":
			return ec2ContentType
		case "host":
			return req.URL.Host
		case "x-amz-date":
			return amzDate
		case "x-amz-security-token":
			return c.token
		}
		return ""
	}
	var canonHeaders strings.Builder
	for _, h := range signedHeaders {
		canonHeaders.WriteString(h + ":" + headerValue(h) + "\n")
	}
	canonical := strings.Join([]string{
		req.Method,
		"/",
		"",
		canonHeaders.String(),
		strings.Join(signedHeaders, ";"),
		sha256Hex(body),
	}, "\n")

	scope := date + "/" + c.region + "/ec2/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex(canonical)
	kDate := hmacSHA256("AWS4"+c.secretKey, date)
	kRegion := hmacSHA256(string(kDate), c.region)
	kService := hmacSHA256(string(kRegion), "ec2")
	kSigning := hmacSHA256(string(kService), "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(string(kSigning), stringToSign))

	req.Header.Set("X-Amz-Date", amzDate)
	if c.token != "" {
		req.Header.Set("X-Amz-Security-Token", c.token)
	}
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.accessKey+"/"+scope+
		", SignedHeaders="+strings.Join(signedHeaders, ";")+
		", Signature="+signature)
}

// setIndexed writes values as prefix.1, prefix.2, … (EC2 Query style).
func setIndexed(params url.Values, prefix string, values []string) {
	for i, v := range values {
		params.Set(fmt.Sprintf("%s.%d", prefix, i+1), v)
	}
}
