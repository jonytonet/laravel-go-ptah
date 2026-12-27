package ptah

import (
	"context"

	"go.laravel.com/crypt"
)

const (
	aiModels        = "ptah_ai_model_configs"
	aiConversations = "ptah_ai_conversations"
)

func aiModelWhere(ctx context.Context, where string, args ...any) (Record, error) {
	return firstRecord(ctx, frag("select * from "+aiModels+" where deleted_at is null and "+where+" order by id limit 1", args...))
}

// aiModelFor is the active model of an id or, without it, the default one.
func aiModelFor(ctx context.Context, id int64) (Record, error) {
	if id > 0 {
		if row, err := aiModelWhere(ctx, "is_active and id = ?", id); err != nil || row != nil {
			return row, err
		}
	}
	return aiModelWhere(ctx, "is_active and is_default")
}

func (p *Ptah) targetOf(ctx context.Context, model Record) aiTarget {
	// A key of another APP_KEY is the same as none: the provider refuses it.
	key, _ := crypt.DecryptString(ctx, textAt(model, "api_key"))
	return aiTarget{
		provider: textAt(model, "provider"), model: textAt(model, "model"), key: key, endpoint: textAt(model, "api_endpoint"),
		maxTokens: max(intValue(model["max_tokens"]), 1), temperature: floatOf(model["temperature"]), timeout: p.cfg.AI.RequestTimeout,
	}
}

func hasAIModel(ctx context.Context) (bool, error) {
	return anyRow(ctx, frag("select 1 from "+aiModels+" where deleted_at is null and is_active limit 1"))
}

// aiChoices are the models a person may pick.
func aiChoices(ctx context.Context) ([]any, error) {
	rows, err := selectRecords(ctx, frag("select id, name, provider, model, is_default from "+aiModels+
		" where deleted_at is null and is_active order by is_default desc, name"))
	out := []any{}
	for _, row := range rows {
		out = append(out, object(row))
	}
	return out, err
}

// setDefaultAIModel leaves one default; the others lose it.
func setDefaultAIModel(ctx context.Context, id int64) error {
	_, err := execute(ctx, frag("update "+aiModels+" set is_default = false where is_default and id <> ?", id))
	return err
}

type conversation struct {
	id, tokens int64
	messages   []any
}

func conversationOf(row Record, err error) (*conversation, error) {
	if row == nil || err != nil {
		return nil, err
	}
	messages := row["messages"]
	if text, ok := messages.(string); ok {
		messages, _ = decodeJSON([]byte(text))
	}
	return &conversation{intValue(row["id"]), intValue(row["tokens_used"]), asList(messages)}, nil
}

// conversationIn is a conversation of the person; nil when it is not theirs.
func conversationIn(ctx context.Context, id, user int64) (*conversation, error) {
	return conversationOf(firstRecord(ctx, frag("select * from "+aiConversations+" where id = ? and user_id = ?", id, user)))
}

func latestConversation(ctx context.Context, user int64) (*conversation, error) {
	return conversationOf(firstRecord(ctx, frag("select * from "+aiConversations+
		" where user_id = ? and title is not null order by created_at desc, id desc limit 1", user)))
}

func (p *Ptah) conversationList(ctx context.Context, user, limit int64) ([]any, error) {
	rows, err := selectRecords(ctx, frag("select id, title, extract(epoch from localtimestamp - updated_at)::bigint as age from "+aiConversations+
		" where user_id = ? and title is not null order by created_at desc, id desc limit ?", user, limit))
	out := []any{}
	for _, row := range rows {
		date := ""
		if row["age"] != nil {
			date = p.ago(max(intValue(row["age"]), 0))
		}
		out = append(out, object{"id": row["id"], "title": firstFilled(textAt(row, "title"), p.t("ai_widget_untitled")), "date": date})
	}
	return out, err
}

func conversationTitle(message string) string {
	if isLonger(message, 60) {
		return clip(message, 60) + "..."
	}
	return message
}

// storeConversation returns the id, which is a new one when id is zero.
func storeConversation(ctx context.Context, id, user int64, session, message string, messages []any, model Record, tokens int64) (int64, error) {
	text, provider, name := string(encodeJSON(messages)), textAt(model, "provider"), textAt(model, "model")
	if id > 0 {
		_, err := execute(ctx, frag("update "+aiConversations+` set messages = ?::json, provider_used = ?, model_used = ?, tokens_used = ?,
			title = coalesce(title, ?::text), updated_at = current_timestamp where id = ?`, text, provider, name, max(tokens, 0), conversationTitle(message), id))
		return id, err
	}
	row, err := firstRecord(ctx, frag("insert into "+aiConversations+` (user_id, session_id, title, messages, provider_used, model_used, tokens_used, created_at, updated_at)
		values (?, left(?, 64), ?, ?::json, ?, ?, ?, current_timestamp, current_timestamp) returning id`,
		user, session, conversationTitle(message), text, provider, name, max(tokens, 0)))
	return intValue(row["id"]), err
}

func tokensToday(ctx context.Context, user int64) (int64, error) {
	row, err := firstRecord(ctx, frag("select coalesce(sum(tokens_used), 0)::bigint as total from "+aiConversations+
		" where user_id = ? and updated_at::date = current_date", user))
	return intValue(row["total"]), err
}
