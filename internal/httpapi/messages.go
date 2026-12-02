package httpapi

import (
	"strings"

	"flowfeed/internal/domain"
)

const (
	internalMessage  = "服务暂时不可用，请稍后重试。"
	rateLimitMessage = "操作过于频繁，请稍后再试。"
)

// Only known validation reasons are exposed. Unknown storage/decoder errors
// must not leak English diagnostics, filesystem paths or internal details.
func invalidMessage(err error) string {
	detail := strings.TrimPrefix(err.Error(), domain.ErrInvalid.Error()+": ")
	messages := map[string]string{
		"password must be 10-128 bytes":          "密码长度须为 10～128 字节，中文字符会占用多个字节。",
		"display_name":                           "显示名称须为 1～64 个字符，且不能包含控制字符。",
		"profile":                                "个人资料有误：显示名称须为 1～64 个字符，个人介绍不能超过 500 个字符。",
		"video title or description":             "作品标题须为 1～120 个字符，介绍不能超过 2000 个字符。",
		"media path":                             "媒体文件信息无效，请重新上传。",
		"video_id":                               "视频编号无效，请刷新后重试。",
		"resource id":                            "资源编号无效，请刷新后重试。",
		"page limit":                             "每页条数须为 1～50 的整数。",
		"follow target":                          "关注对象无效，不能关注自己。",
		"reaction kind":                          "互动类型无效，请刷新后重试。",
		"reaction command":                       "互动操作信息无效，请刷新后重试。",
		"comment body":                           "评论须为 1～1000 个字符，且不能只包含空白。",
		"comment_id":                             "评论编号无效，请刷新后重试。",
		"behavior id":                            "行为记录标识无效，请刷新后重试。",
		"behavior kind":                          "行为记录类型无效，请刷新后重试。",
		"duration_ms":                            "播放停留时长无效，请刷新页面后重试。",
		"behavior timestamp":                     "行为记录时间无效，请检查设备时间后重试。",
		"application/json required":              "请求格式不正确，请使用 JSON 格式提交。",
		"malformed JSON":                         "提交的数据格式不正确，请检查输入后重试。",
		"one JSON value required":                "每次请求只能提交一组数据。",
		"malformed or excessive multipart parts": "上传内容不完整或文件数量超出限制，请重新选择文件。",
		"video file required":                    "请选择要上传的视频文件。",
		"upload owned media before publishing":   "请先上传本人的视频和封面，再发布作品。",
		"media too large":                        "上传文件过大：视频不能超过 128 MB，封面不能超过 5 MB。",
		"invalid media kind":                     "上传文件类型无效，请重新选择文件。",
		"malformed feed cursor":                  "翻页信息无效，请刷新列表后重试。",
		"malformed hot cursor":                   "热榜翻页信息无效，请刷新榜单后重试。",
		"limit must be 1..100":                   "每页条数无效，请重新加载列表。",
	}
	if message, ok := messages[detail]; ok {
		return message
	}
	if strings.HasPrefix(detail, "unsupported media type: ") {
		return "不支持此文件格式：视频请使用 MP4 或 WebM，封面请使用 JPG、PNG 或 WebP。"
	}
	return "提交的内容或参数不正确，请检查后重试。"
}
