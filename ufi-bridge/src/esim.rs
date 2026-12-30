use serde_json::Value;
use telrio_proto::{
    sanitize_confirmation_code, sanitize_esim_nickname, ActivationCode, EsimOp,
};

/// Builds the Hub `Esim` operation from a local `command` request with `name: "esim"`.
pub fn parse_op(request: &Value) -> Result<EsimOp, String> {
    match request.get("action").and_then(Value::as_str).unwrap_or("") {
        "preview" => Ok(EsimOp::Preview {
            activation_code: activation_code(request)?,
        }),
        "install" => {
            let activation_code = activation_code(request)?;
            let expected_eid = required(request, "expected_eid", "invalid_eid")?;
            let expected_iccid = required(request, "expected_iccid", "invalid_iccid")?;
            let confirmation_code = match request.get("confirmation_code").and_then(Value::as_str) {
                Some(raw) => sanitize_confirmation_code(Some(raw)).map_err(str::to_string)?,
                None => None,
            };
            Ok(EsimOp::Install {
                activation_code,
                expected_eid,
                expected_iccid,
                confirmation_code,
            })
        }
        "switch" => Ok(EsimOp::Switch {
            iccid: required(request, "iccid", "invalid_iccid")?,
        }),
        "rename" => {
            let iccid = required(request, "iccid", "invalid_iccid")?;
            let raw = request.get("nickname").and_then(Value::as_str).unwrap_or("");
            let nickname = sanitize_esim_nickname(raw).map_err(str::to_string)?;
            Ok(EsimOp::Rename { iccid, nickname })
        }
        "delete" => Ok(EsimOp::Delete {
            iccid: required(request, "iccid", "invalid_iccid")?,
        }),
        _ => Err("invalid_action".into()),
    }
}

fn activation_code(request: &Value) -> Result<ActivationCode, String> {
    let raw = request.get("activation_code").and_then(Value::as_str).unwrap_or("");
    raw.trim().parse::<ActivationCode>().map_err(str::to_string)
}

fn required(request: &Value, key: &str, error: &str) -> Result<String, String> {
    let value = request.get(key).and_then(Value::as_str).unwrap_or("").trim();
    if value.is_empty() {
        Err(error.to_string())
    } else {
        Ok(value.to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use telrio_proto::EsimOp;

    fn parse(value: Value) -> Result<EsimOp, String> {
        parse_op(&value)
    }

    #[test]
    fn preview_parses_activation_code_and_reports_bad_codes() {
        let op = parse(serde_json::json!({
            "action": "preview",
            "activation_code": " LPA:1$RSP.Example.com$MATCH-1$1.3.6.1$1 ",
        }))
        .unwrap();
        match op {
            EsimOp::Preview { activation_code } => {
                assert_eq!(activation_code.smdp(), "rsp.example.com");
                assert_eq!(activation_code.matching_id(), "MATCH-1");
                assert!(activation_code.confirmation_code_required());
            }
            other => panic!("unexpected op {other:?}"),
        }
        assert_eq!(
            parse(serde_json::json!({"action": "preview", "activation_code": "not-an-lpa"})),
            Err("invalid_activation_code".to_string())
        );
        assert_eq!(
            parse(serde_json::json!({"action": "preview"})),
            Err("invalid_activation_code".to_string())
        );
    }

    #[test]
    fn install_requires_expected_identity_and_sanitizes_confirmation_code() {
        let base = serde_json::json!({
            "action": "install",
            "activation_code": "LPA:1$smdp.example.com$MATCH-1",
            "expected_eid": " 89049032000000000000000000000001 ",
            "expected_iccid": "8986001",
        });
        match parse(base.clone()).unwrap() {
            EsimOp::Install { expected_eid, expected_iccid, confirmation_code, .. } => {
                assert_eq!(expected_eid, "89049032000000000000000000000001");
                assert_eq!(expected_iccid, "8986001");
                assert_eq!(confirmation_code, None);
            }
            other => panic!("unexpected op {other:?}"),
        }
        let mut with_code = base.clone();
        with_code["confirmation_code"] = serde_json::json!(" 1234 ");
        match parse(with_code).unwrap() {
            EsimOp::Install { confirmation_code, .. } => {
                assert_eq!(confirmation_code.as_deref(), Some("1234"));
            }
            other => panic!("unexpected op {other:?}"),
        }
        let mut blank_code = base.clone();
        blank_code["confirmation_code"] = serde_json::json!("   ");
        match parse(blank_code).unwrap() {
            EsimOp::Install { confirmation_code, .. } => assert_eq!(confirmation_code, None),
            other => panic!("unexpected op {other:?}"),
        }
        let mut missing_eid = base.clone();
        missing_eid.as_object_mut().unwrap().remove("expected_eid");
        assert_eq!(parse(missing_eid), Err("invalid_eid".to_string()));
        let mut missing_iccid = base;
        missing_iccid.as_object_mut().unwrap().remove("expected_iccid");
        assert_eq!(parse(missing_iccid), Err("invalid_iccid".to_string()));
    }

    #[test]
    fn switch_rename_delete_validate_iccid_and_nickname() {
        assert_eq!(
            parse(serde_json::json!({"action": "switch", "iccid": " 8986001 "})),
            Ok(EsimOp::Switch { iccid: "8986001".into() })
        );
        assert_eq!(
            parse(serde_json::json!({"action": "switch", "iccid": "  "})),
            Err("invalid_iccid".to_string())
        );
        assert_eq!(
            parse(serde_json::json!({"action": "delete", "iccid": "8986001"})),
            Ok(EsimOp::Delete { iccid: "8986001".into() })
        );
        assert_eq!(
            parse(serde_json::json!({"action": "rename", "iccid": "8986001", "nickname": "  "})),
            Ok(EsimOp::Rename { iccid: "8986001".into(), nickname: String::new() })
        );
        assert_eq!(
            parse(serde_json::json!({"action": "rename", "iccid": "8986001", "nickname": "\u{202E}英国卡"})),
            Ok(EsimOp::Rename { iccid: "8986001".into(), nickname: "英国卡".into() })
        );
        let too_long = "卡".repeat(22);
        assert_eq!(
            parse(serde_json::json!({"action": "rename", "iccid": "8986001", "nickname": too_long})),
            Err("esim_nickname_too_long".to_string())
        );
        assert_eq!(
            parse(serde_json::json!({"action": "rename", "nickname": "x"})),
            Err("invalid_iccid".to_string())
        );
        assert_eq!(
            parse(serde_json::json!({"action": "enable", "iccid": "8986001"})),
            Err("invalid_action".to_string())
        );
    }
}
