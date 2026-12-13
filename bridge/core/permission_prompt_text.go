package core

// MsgPermissionReplyLine is the trailing "reply allow / deny / allow all"
// sentence of MsgPermissionPrompt. sendPermissionPrompt drops it where the
// platform renders buttons, so a card with buttons does not also ask the user
// to type the answer.
const MsgPermissionReplyLine MsgKey = "permission_reply_line"
