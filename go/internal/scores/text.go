package scores

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Text renders descriptive MCP text for tools whose protocol surface includes
// prose as well as machine-readable structuredContent. Consumers of Handlers
// can continue using the structured object without depending on MCP transport.
func Text(name string, raw json.RawMessage, value any) string {
	a := Args{}
	_ = json.Unmarshal(raw, &a)
	r := asMap(value)
	if r == nil {
		return ""
	}
	switch name {
	case "query_b50", "query_computed_b50":
		return summary(r, a)
	case "query_b50_batch":
		return fmt.Sprintf("水鱼 B50：成功 %v，失败 %v。", asMap(r["counts"])["success"], asMap(r["counts"])["failure"])
	case "maimai_lxns_oauth_url":
		return "打开落雪授权链接完成授权：\n" + str(r["authorizationUrl"]) + "\n授权完成后提交回调 code。"
	case "maimai_lxns_bind_code":
		return "落雪 OAuth 已绑定。"
	case "maimai_lxns_prepare_poke":
		return "已收到落雪授权，等待原用户在原会话拍一拍当前机器人确认。"
	case "maimai_lxns_confirm_poke":
		switch r["status"] {
		case "confirmed":
			return "落雪 OAuth 已确认绑定。"
		case "context_mismatch":
			return "待确认绑定与当前用户、适配器、会话或机器人不匹配。"
		case "expired":
			return "待确认绑定已过期，请重新授权。"
		default:
			return "没有找到待确认的落雪 OAuth 绑定。"
		}
	case "maimai_lxns_status":
		if r["bound"] == true {
			return "落雪 OAuth：已绑定。"
		}
		if r["pending"] == true {
			return "落雪 OAuth：等待拍一拍确认。"
		}
		return "落雪 OAuth：未绑定。"
	case "maimai_lxns_unbind":
		if r["changed"] == true {
			return "落雪 OAuth 已解绑。"
		}
		return "当前没有已绑定的落雪 OAuth。"
	case "qq_identity_job_status", "refresh_qq_identity_cache":
		return str(r["text"])
	case "qq_identity_cache_status":
		s := asMap(r["stats"])
		return fmt.Sprintf("QQ 身份缓存：好友 %v，群 %v，群成员记录 %v，唯一 QQ %v。", s["friendCount"], s["groupCount"], s["groupMemberRows"], s["uniqueUsers"])
	case "get_qq_identity":
		id := asMap(r["identity"])
		if id == nil {
			return "QQ " + str(a["qq"]) + " 不在当前 QQ 身份缓存中。"
		}
		return "QQ: " + str(id["qq"]) + "\nQQ昵称: " + first(str(id["qqNickname"]), str(id["friendNickname"]), "未知")
	case "resolve_qq_identity":
		rows, ok := r["matches"].([]Args)
		if !ok || len(rows) == 0 {
			return "没有从 QQ 身份缓存中找到：" + str(r["query"])
		}
		b := strings.Builder{}
		fmt.Fprintf(&b, "找到 %d 个候选", len(rows))
		if r["ambiguous"] == true {
			b.WriteString("（存在重名，请让用户选择 QQ）")
		}
		for _, v := range rows {
			fmt.Fprintf(&b, "\n%s %s", str(v["qq"]), str(v["qqNickname"]))
		}
		return b.String()
	}
	return ""
}
