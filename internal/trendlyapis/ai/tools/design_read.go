package tools

import (
	"context"
	"errors"
	"strings"

	"github.com/idivarts/backend-sls/internal/models/trendlymodels"
	"github.com/idivarts/backend-sls/internal/trendlyapis/ai/brandkit"
	"github.com/idivarts/backend-sls/pkg/openrouter"
)

/*
 * The design tools.
 *
 * These exist for the agent that is sitting IN a film — the web Design
 * Studio and the desktop's local agent — which until now was handed its
 * whole world up front: the film, the post, the brand kit, every turn,
 * whether or not the turn needed any of it. These make the same facts
 * fetchable, so the standing context can shrink to the ids and a sentence
 * saying what can be asked for.
 */

/*
 * DesignBrief builds the film facts for one design.
 *
 * A function variable, not an import: the builder lives in package `ai`,
 * which imports THIS package, so a direct call would be a cycle. `ai` fills
 * it in at init. Nil only in a test binary that does not link `ai`, which
 * the handler reports rather than panicking on.
 */
var DesignBrief func(ctx context.Context, brandID, designID string) (string, error)

var errNoBriefBuilder = errors.New("the design brief is not available in this process")

func designBrief() Registered {
	return Registered{
		Tool: openrouter.NewFunctionTool(
			"get_design_brief",
			"Read the facts about one design's film: its length, frame size, every clip on the timeline with its track, start and duration, the media it uses and anything unresolved. This is what the studio's own context panel shows. Call it when you need to know what is already in the film before changing it.",
			openrouter.ObjectSchema(map[string]any{
				"designId": openrouter.StringProp("The design to read. Required."),
			}, []string{"designId"}),
		),
		Handler: func(ctx context.Context, brandID string, args map[string]any) (any, error) {
			id := argStr(args, "designId")
			if id == "" {
				return nil, errors.New("designId is required")
			}
			if DesignBrief == nil {
				return nil, errNoBriefBuilder
			}
			/*
			 * Does it exist, before asking what is in it.
			 *
			 * The builder answers "" both for a design with no film and
			 * for a design that is not there — a brand it does not belong
			 * to, or an id the model invented. Reporting both as "no film
			 * yet" invites the model to start writing one into a design
			 * that does not exist, and then to wonder why nothing
			 * appeared.
			 */
			d, err := trendlymodels.GetDesign(ctx, brandID, id)
			if err != nil {
				return nil, err
			}
			if d == nil {
				return map[string]any{"found": false, "designId": id,
					"note": "There is no design with this id in this brand."}, nil
			}
			brief, err := DesignBrief(ctx, brandID, id)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(brief) == "" {
				return map[string]any{"designId": id, "note": "There is no film in this design yet."}, nil
			}
			return map[string]any{"designId": id, "brief": brief}, nil
		},
	}
}

func designDetails() Registered {
	return Registered{
		Tool: openrouter.NewFunctionTool(
			"get_design",
			"Read one design's record: its name, format, length, which content it is linked to (if any), its render and preview state, its declared variables and how many revisions it has. Not the film itself — use get_design_brief for what is on the timeline.",
			openrouter.ObjectSchema(map[string]any{
				"designId": openrouter.StringProp("The design to read. Required."),
			}, []string{"designId"}),
		),
		Handler: func(ctx context.Context, brandID string, args map[string]any) (any, error) {
			id := argStr(args, "designId")
			if id == "" {
				return nil, errors.New("designId is required")
			}
			d, err := trendlymodels.GetDesign(ctx, brandID, id)
			if err != nil {
				return nil, err
			}
			if d == nil {
				return map[string]any{"found": false, "designId": id}, nil
			}
			return map[string]any{"found": true, "design": summarizeDesign(*d)}, nil
		},
	}
}

func designsForContent() Registered {
	return Registered{
		Tool: openrouter.NewFunctionTool(
			"get_designs_for_content",
			"List the designs made for one content/post, newest first. Use it to find out whether a post already has a film — and which one — before making another.",
			openrouter.ObjectSchema(map[string]any{
				"contentId": openrouter.StringProp("The content to look under. Required."),
				"limit":     openrouter.NumberProp("How many to return. Default 10."),
			}, []string{"contentId"}),
		),
		Handler: func(ctx context.Context, brandID string, args map[string]any) (any, error) {
			cid := argStr(args, "contentId")
			if cid == "" {
				return nil, errors.New("contentId is required")
			}
			list, err := trendlymodels.ListDesignsForContent(ctx, brandID, cid, argInt(args, "limit", 10))
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, 0, len(list))
			for _, d := range list {
				out = append(out, summarizeDesign(d))
			}
			return map[string]any{"contentId": cid, "count": len(out), "designs": out}, nil
		},
	}
}

func brandKitCSSTool() Registered {
	return Registered{
		Tool: openrouter.NewFunctionTool(
			"get_brand_kit_css",
			"Get the brand's colours, type and logos as CSS custom properties, ready to paste into a film's stylesheet: --brand-primary, --brand-font-display, --brand-logo and one --brand-logo-<variant> for every logo the brand has uploaded (primary, white, icon). Use it whenever you are writing or restyling a film, so it looks like the brand instead of a stock template.",
			openrouter.ObjectSchema(map[string]any{}, nil),
		),
		Handler: func(ctx context.Context, brandID string, args map[string]any) (any, error) {
			ds, err := trendlymodels.GetDesignSystem(ctx, brandID)
			if err != nil {
				return nil, err
			}
			// The brand's avatar is the fallback when no logo has been
			// uploaded: a film with the wrong mark beats a film with none.
			var fallback string
			var b trendlymodels.Brand
			if err := b.Get(brandID); err == nil && b.Image != nil {
				fallback = *b.Image
			}
			css := brandkit.CSS(ds, fallback)
			if strings.TrimSpace(css) == "" {
				return map[string]any{"hasBrandKit": false, "note": "This brand has no design system or logo yet — pick a palette and say which you chose."}, nil
			}
			return map[string]any{"hasBrandKit": true, "css": css}, nil
		},
	}
}

func summarizeDesign(d trendlymodels.Design) map[string]any {
	m := map[string]any{
		"id":           d.ID,
		"name":         d.Name,
		"format":       d.Format,
		"createdAt":    d.CreatedAt,
		"updatedAt":    d.UpdatedAt,
		"hasFilm":      d.ProjectPrefix != "",
		"revisions":    len(d.Revisions),
		"linkedToPost": d.ContentID != "",
	}
	if d.ContentID != "" {
		m["contentId"] = d.ContentID
	}
	if d.DurationMs > 0 {
		m["durationMs"] = d.DurationMs
	}
	if d.RenderStatus != "" {
		m["renderStatus"] = d.RenderStatus
	}
	if d.RenderURL != "" {
		m["renderUrl"] = d.RenderURL
	}
	if len(d.Variables) > 0 {
		m["variables"] = d.Variables
	}
	return m
}
