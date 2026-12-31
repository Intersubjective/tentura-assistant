package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Intersubjective/tentura-assistant/internal/agent"
	"github.com/Intersubjective/tentura-assistant/internal/catalog"
	"github.com/Intersubjective/tentura-assistant/internal/tentura"
)

var (
	errCatalog  = errors.New("MCP catalogue unavailable")
	errLookup   = errors.New("Tentura lookup failed")
	errNotFound = errors.New("item not visible")
)

type lister interface {
	List(context.Context, string) (catalog.List, error)
}

func (t *turn) loadCatalog(ctx context.Context) error {
	api, ok := t.api.(lister)
	if !ok || t.list != nil {
		return nil
	}
	fetch := func() (catalog.List, error) {
		defer agent.Measure(ctx, "mcp", "tools/list")()
		return api.List(ctx, t.Token.Access)
	}
	list, err := fetch()
	if errors.Is(err, tentura.ErrUnauthorized) {
		if err = t.refresh(ctx); err != nil {
			return err
		}
		list, err = fetch()
	}
	if errors.Is(err, tentura.ErrUnauthorized) || err == nil && len(list) == 0 {
		return tentura.ErrUnauthorized
	}
	if err != nil {
		return errors.Join(errCatalog, err)
	}
	t.list = list
	return nil
}

func readResult(b json.RawMessage) (json.RawMessage, error) {
	var r struct{ Code string }
	if json.Unmarshal(b, &r) == nil && r.Code != "" {
		switch {
		case strings.Contains(r.Code, "scope"), strings.Contains(r.Code, "unauthorized"):
			return nil, tentura.ErrUnauthorized
		case strings.Contains(r.Code, "not_found"), strings.Contains(r.Code, "forbidden"):
			return nil, errNotFound
		}
		return nil, errLookup
	}
	return b, nil
}

func (l language) failure(err error) string {
	switch {
	case errors.Is(err, tentura.ErrUnauthorized):
		return l.tr("Your Tentura connection has expired or lacks permission. Review /memory, then use /disconnect (clears chat and saved facts) and /connect. Allow the requested permissions.", "Права Tentura истекли или их недостаточно. Проверьте /memory, нажмите /disconnect (удалит локальную переписку и память), затем /connect и разрешите нужные действия.")
	case errors.Is(err, context.DeadlineExceeded):
		return l.tr("Time ran out. Check Tentura before repeating an action, or try a narrower question.", "Время ожидания истекло. Перед повтором действия проверьте Tentura или уточните вопрос.")
	case errors.Is(err, errCatalog):
		return l.tr("Could not load available actions from Tentura. Try again later.", "Не удалось загрузить список возможностей Tentura. Попробуйте позже.")
	case errors.Is(err, errNotFound):
		return l.tr("Not found or not visible to your account. Check the name and your access in Tentura.", "Объект не найден или недоступен. Проверьте название и права в Tentura.")
	case errors.Is(err, errLookup):
		return l.tr("Tentura could not return these data. Check your access and specify what to look for.", "Не удалось получить данные из Tentura. Проверьте доступ и уточните, что найти.")
	}
	switch agent.Failure(err) {
	case "arguments":
		return l.tr("I couldn't match the action to valid parameters. Please specify one action and the exact name or title.", "Не удалось подобрать параметры. Укажите одно действие и точное имя или название.")
	case "steps", "result", "input":
		return l.tr("Too much information for one turn. Try a shorter question, a specific name or a smaller list.", "Слишком много данных для одного ответа. Сократите вопрос, укажите имя или попросите меньше результатов.")
	case "model":
		return l.tr("The AI service could not produce a reply. Try again later or simplify the question.", "Сервис ИИ не смог подготовить ответ. Попробуйте позже или упростите вопрос.")
	}
	return l.tr("The service did not respond as expected. Check Tentura before repeating an action.", "Сервис не ответил как ожидалось. Проверьте результат в Tentura, прежде чем повторять действие.")
}
