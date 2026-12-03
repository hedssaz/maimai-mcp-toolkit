use std::{
    collections::HashMap,
    sync::{Arc, Mutex},
    time::{Duration, Instant},
};

use reqwest::{Client, Url, header::AUTHORIZATION};
use secrecy::{ExposeSecret, SecretString};
use serde::Deserialize;
use sha2::{Digest, Sha256};

use super::super::{
    DivingFishGame, DivingFishRequest, ProviderError, ProviderErrorCode, QueryValue,
};

const GRANT: &str = "urn:diving-fish:params:oauth:grant-type:on-behalf-of";
const MAX_TOKEN_RESPONSE: usize = 16 * 1024;

#[derive(Clone)]
pub(super) struct OAuth {
    http: Client,
    url: Url,
    id: String,
    secret: SecretString,
    cache: Arc<Mutex<HashMap<(String, &'static str), Cached>>>,
}

struct Cached {
    token: SecretString,
    expires: Instant,
}

#[derive(Deserialize)]
struct TokenResponse {
    access_token: Option<SecretString>,
    expires_in: Option<u64>,
    error: Option<String>,
    token_type: Option<String>,
}

impl OAuth {
    pub(super) fn new(http: Client, url: Url, id: String, secret: SecretString) -> Self {
        Self {
            http,
            url,
            id,
            secret,
            cache: Arc::default(),
        }
    }

    pub(super) fn http(&self) -> &Client {
        &self.http
    }

    pub(super) async fn authorize(
        &self,
        request: &mut DivingFishRequest,
    ) -> Result<SecretString, ProviderError> {
        let target = take_target(request)?;
        let subject = format!(
            "ref:{:x}",
            Sha256::digest(format!("{}:{}", self.id, target))
        );
        let scope = match request.operation.metadata().game {
            DivingFishGame::MaimaiDxProber => "prober.records.read",
            DivingFishGame::ChunithmProber => "chunithm.records.read",
        };
        let key = (subject, scope);
        if let Ok(cache) = self.cache.lock()
            && let Some(entry) = cache.get(&key)
            && entry.expires > Instant::now()
        {
            return Ok(entry.token.clone());
        }

        let started = Instant::now();
        let mut response = self
            .http
            .post(self.url.clone())
            .timeout(request.timeout)
            .form(&[
                ("grant_type", GRANT),
                ("client_id", self.id.as_str()),
                ("client_secret", self.secret.expose_secret()),
                ("subject", key.0.as_str()),
                ("scope", scope),
            ])
            .send()
            .await
            .map_err(network_error)?;
        let status = response.status();
        if status.is_redirection() {
            return Err(ProviderError::redirect(status.as_u16()));
        }
        if status.as_u16() == 429 {
            return Err(ProviderError::http(429, None));
        }
        let mut body = Vec::new();
        while let Some(chunk) = response.chunk().await.map_err(network_error)? {
            if body.len().saturating_add(chunk.len()) > MAX_TOKEN_RESPONSE {
                return Err(ProviderError::body_too_large(status.as_u16()));
            }
            body.extend_from_slice(&chunk);
        }
        let result = serde_json::from_slice::<TokenResponse>(&body).ok();
        if !status.is_success() {
            return match result.as_ref().and_then(|value| value.error.as_deref()) {
                Some("consent_required") => Err(ProviderError::new(
                    ProviderErrorCode::AuthRequired,
                    "请先在水鱼完成应用授权或绑定（consent_required）",
                )),
                Some("invalid_client" | "invalid_scope") => Err(ProviderError::new(
                    ProviderErrorCode::InvalidConfiguration,
                    "请检查水鱼 OAuth 应用配置和已批准权限",
                )),
                _ => Err(ProviderError::http(status.as_u16(), None)),
            };
        }
        let result = result.ok_or_else(invalid_token_response)?;
        if !result
            .token_type
            .as_deref()
            .is_some_and(|kind| kind.eq_ignore_ascii_case("bearer"))
        {
            return Err(invalid_token_response());
        }
        let token = result
            .access_token
            .filter(|token| valid_token(token.expose_secret()))
            .ok_or_else(invalid_token_response)?;
        let ttl = result
            .expires_in
            .filter(|ttl| *ttl > 0)
            .ok_or_else(invalid_token_response)?;
        if let Ok(mut cache) = self.cache.lock() {
            cache.retain(|_, value| value.expires > started);
            if cache.len() < 1024 {
                cache.insert(
                    key,
                    Cached {
                        token: token.clone(),
                        expires: started + Duration::from_secs(ttl.min(900).saturating_sub(15)),
                    },
                );
            }
        }
        Ok(token)
    }

    pub(super) fn invalidate(&self, token: &SecretString) {
        if let Ok(mut cache) = self.cache.lock() {
            cache.retain(|_, entry| entry.token.expose_secret() != token.expose_secret());
        }
    }
}

pub(super) fn apply_bearer(
    builder: reqwest::RequestBuilder,
    token: &SecretString,
) -> Result<reqwest::RequestBuilder, ProviderError> {
    let mut value =
        reqwest::header::HeaderValue::from_str(&format!("Bearer {}", token.expose_secret()))
            .map_err(|_| invalid_token_response())?;
    value.set_sensitive(true);
    Ok(builder.header(AUTHORIZATION, value))
}

fn take_target(request: &mut DivingFishRequest) -> Result<String, ProviderError> {
    if request.body.as_ref().is_some_and(|body| !body.is_object()) {
        return Err(ProviderError::new(
            ProviderErrorCode::InvalidRequest,
            "水鱼 OAuth 请求体必须是 JSON 对象",
        ));
    }
    let mut targets = Vec::new();
    for key in ["qq", "username"] {
        if let Some(value) = request.query.remove(key) {
            match value {
                QueryValue::Single(value) => targets.push(value),
                QueryValue::Multiple(_) => return Err(invalid_target()),
            }
        }
        if let Some(value) = request
            .body
            .as_mut()
            .and_then(|body| body.as_object_mut())
            .and_then(|body| body.remove(key))
        {
            match value {
                serde_json::Value::String(value) => targets.push(value),
                serde_json::Value::Number(value) if key == "qq" && value.is_u64() => {
                    targets.push(value.to_string())
                }
                _ => return Err(invalid_target()),
            }
        }
    }
    match targets.as_slice() {
        [target] if !target.trim().is_empty() => Ok(target.clone()),
        _ => Err(invalid_target()),
    }
}

fn valid_token(value: &str) -> bool {
    !value.is_empty()
        && value
            .bytes()
            .all(|c| c.is_ascii_alphanumeric() || b"-._~+/=".contains(&c))
}

fn invalid_target() -> ProviderError {
    ProviderError::new(
        ProviderErrorCode::InvalidRequest,
        "水鱼 OAuth 查询必须提供一个 qq 或 username",
    )
}

fn invalid_token_response() -> ProviderError {
    ProviderError::new(
        ProviderErrorCode::InvalidConfiguration,
        "水鱼 OAuth 返回的令牌格式无效",
    )
}

fn network_error(error: reqwest::Error) -> ProviderError {
    if error.is_timeout() {
        ProviderError::new(ProviderErrorCode::Timeout, "水鱼 OAuth 请求超时")
    } else {
        ProviderError::new(ProviderErrorCode::Network, "水鱼 OAuth 请求失败")
    }
}
