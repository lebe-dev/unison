import { describe, expect, it } from "vitest";
import { HIDDEN, maskSensitive, sensitiveSpans } from "./sensitive";

/** hidden returns the part of the text that a span covers. */
function hidden(text: string): string[] {
  return sensitiveSpans(text).map((span) => text.slice(span.start, span.end));
}

describe("sensitiveSpans", () => {
  it("finds tokens with known prefixes", () => {
    const text = [
      "openai sk-abcdefghijklmnopqrstuvwxyz012345",
      "stripe sk_live_abcdefghijklmnop",
      "stripe rk_test_abcdefghijklmnop",
      "github ghp_abcdefghijklmnopqrstuvwxyz0123456789",
      "github github_pat_abcdefghijklmnopqrst",
      "gitlab glpat-abcdefghijklmnopqrst",
      "slack xoxb-123456789012-abcdefghij",
      "google AIzaSyA1234567890abcdefghijklmnopqrstuvw",
      "aws AKIAIOSFODNN7EXAMPLE",
      "npm npm_abcdefghijklmnopqrstuvwxyz0123456789",
      "telegram 123456789:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
    ].join("\n");

    expect(hidden(text)).toEqual([
      "sk-abcdefghijklmnopqrstuvwxyz012345",
      "sk_live_abcdefghijklmnop",
      "rk_test_abcdefghijklmnop",
      "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
      "github_pat_abcdefghijklmnopqrst",
      "glpat-abcdefghijklmnopqrst",
      "xoxb-123456789012-abcdefghij",
      "AIzaSyA1234567890abcdefghijklmnopqrstuvw",
      "AKIAIOSFODNN7EXAMPLE",
      "npm_abcdefghijklmnopqrstuvwxyz0123456789",
      "123456789:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
    ]);
  });

  it("finds JSON web tokens", () => {
    const token =
      "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnopqrstuvwxyz012345";

    expect(hidden(`Authorization: ${token}`)).toEqual([token]);
  });

  it("finds private keys as one block", () => {
    const key = "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----";

    expect(hidden(`before\n${key}\nafter`)).toEqual([key]);
  });

  it("finds the password of a URL", () => {
    expect(hidden("https://user:supersecret@example.com/path")).toEqual(["supersecret"]);
  });

  it("finds credentials of an Authorization header", () => {
    expect(hidden("Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345")).toEqual([
      "abcdefghijklmnopqrstuvwxyz012345",
    ]);
  });

  it("finds values assigned to secret names", () => {
    const text = [
      "password=hunter2",
      "api_key: abcd1234efgh5678",
      "token = 'abcdefgh'",
      '"client_secret": "s3cr3t-value"',
      "db_pwd=topsecret",
    ].join("\n");

    expect(hidden(text)).toEqual([
      "hunter2",
      "abcd1234efgh5678",
      "abcdefgh",
      "s3cr3t-value",
      "topsecret",
    ]);
  });

  it("skips placeholders and empty values", () => {
    const text = [
      "token=<your token>",
      "password={{ password }}",
      "secret=",
      "api_key=null",
      "api_key=${API_KEY}",
      "password=****",
      "secret=undefined",
      "pwd=xxxx",
      "token=abc",
    ].join("\n");

    expect(sensitiveSpans(text)).toEqual([]);
  });

  it("does not hide ordinary words", () => {
    expect(sensitiveSpans("the password manager and the token bucket")).toEqual([]);
  });

  it("returns sorted spans that do not overlap", () => {
    const spans = sensitiveSpans("api_key=sk-abcdefghijklmnopqrstuvwxyz012345");

    expect(spans).toHaveLength(1);
    expect(spans[0].start).toBe("api_key=".length);
  });

  it("hides several secrets in one text", () => {
    const text =
      "url https://user:supersecret@example.com password=hunter2 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789";

    expect(maskSensitive(text)).toBe(
      `url https://user:${HIDDEN}@example.com password=${HIDDEN} token=${HIDDEN}`,
    );
  });
});

describe("maskSensitive", () => {
  it("replaces the secret and keeps the rest", () => {
    expect(maskSensitive("password=hunter2 and more")).toBe(`password=${HIDDEN} and more`);
  });

  it("keeps the quotes of an assigned value", () => {
    expect(maskSensitive('"password": "hunter2"')).toBe(`"password": "${HIDDEN}"`);
  });

  it("leaves text without secrets alone", () => {
    expect(maskSensitive("nothing to hide")).toBe("nothing to hide");
  });
});
