package brain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/imagegen"
	"github.com/ollama/ollama/api"
)

const generateImageToolName = "generate_image"

// imageShapes are the sizes generate_image offers, in pixels.
var imageShapes = map[string][2]int{
	"square":    {1024, 1024},
	"portrait":  {832, 1216},
	"landscape": {1216, 832},
}

func generateImageTool() api.Tool {
	return api.Tool{
		Type: "function",
		Function: api.ToolFunction{
			Name:        generateImageToolName,
			Description: "Create a new picture from a description and save it as a PNG in your work directory. Use it when the user asks you to draw, make, generate or send a picture of something that does not exist as a file. Describe the picture in detail: subject, setting, style, lighting. The result gives the file's path and the exact Markdown line that shows it in the chat; put that line in your reply. A picture can take minutes to make. If it fails, tell the user the reason it gives; never claim a picture you did not get.",
			Parameters: api.ToolFunctionParameters{
				Type:     "object",
				Required: []string{"prompt"},
				Properties: orderedProps(map[string]api.ToolProperty{
					"prompt": {Type: api.PropertyType{"string"}, Description: "What the picture shows, in detail."},
					"shape":  {Type: api.PropertyType{"string"}, Enum: []any{"square", "portrait", "landscape"}, Description: "Picture shape. Default square."},
				}),
			},
		},
	}
}

// pictureMakerOff is what generate_image answers while no picture maker is
// selected, so the model can tell the user what to set up instead of
// guessing why it cannot make pictures. It names the program that is
// running: a product's model told to run `obey-voice` goes looking for a
// command its user does not have.
func pictureMakerOff() string {
	running := config.CurrentProduct()
	return "picture making is off in " + running.Name + " (image_generation: off). " +
		"It needs a ComfyUI server running with an image model; " + running.Name + " does not install either. " +
		"Once ComfyUI is running, turn it on with `" + running.Command + " config set image_generation comfyui` " +
		"(and `" + running.Command + " config set comfyui_url <address>` if it is not at " + config.DefaultComfyUIURL + "), " +
		"then start a new conversation"
}

// unavailable answers every request with why no picture can be made.
type unavailable struct{ reason string }

func (u unavailable) Generate(context.Context, imagegen.Request) ([]byte, error) {
	return nil, errors.New(u.reason)
}

// newImageGenerator builds each turn's picture maker; tests replace it.
var newImageGenerator = imageGenerator

// imageGenerator is the picture maker the config selects. With none selected,
// or an unusable address, it is one that says why.
func imageGenerator(cfg *config.Config) imagegen.Generator {
	if config.ImageGenerationOf(cfg) != config.ImageGenerationComfyUI {
		return unavailable{pictureMakerOff()}
	}
	gen, err := imagegen.NewComfyUI(cfg.ComfyUIURL, cfg.ImageWorkflow)
	if err != nil {
		return unavailable{err.Error() + "; fix it with `" + config.CurrentProduct().Command + " config set comfyui_url <address>`"}
	}
	return gen
}

// generateImage makes the picture args describe and saves it at the top of
// workDir, where a reply can attach it and image repair finds it. picture is
// the reply line that shows it, empty when no picture was made.
func generateImage(ctx context.Context, gen imagegen.Generator, workDir string, args map[string]any) (text string, picture madePicture, end toolEnd) {
	// A picture maker that cannot run says so before any argument is checked:
	// fixing the call would only lead to the same refusal.
	if off, ok := gen.(unavailable); ok {
		return failPicture("the picture was not made: " + off.reason)
	}
	prompt, _ := args["prompt"].(string)
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return failPicture("prompt is required")
	}
	shape, _ := args["shape"].(string)
	shape = strings.ToLower(strings.TrimSpace(shape))
	if shape == "" {
		shape = "square"
	}
	size, ok := imageShapes[shape]
	if !ok {
		return failPicture(fmt.Sprintf("shape %q is not one of square, portrait, landscape", shape))
	}
	dir, err := filepath.Abs(workDir)
	if strings.TrimSpace(workDir) == "" || err != nil {
		return failPicture("there is no work directory to save the picture in")
	}
	png, err := gen.Generate(ctx, imagegen.Request{Prompt: prompt, Width: size[0], Height: size[1]})
	if err != nil {
		return failPicture("the picture was not made: " + err.Error())
	}
	path := filepath.Join(dir, pictureFileName(prompt))
	if err := os.WriteFile(path, png, 0o644); err != nil {
		return failPicture("the picture was made but not saved: " + err.Error())
	}
	picture = madePicture{path: path, line: fmt.Sprintf("![%s](<%s>)", generatedCaption(prompt), path)}
	return fmt.Sprintf("Created %s (%dx%d PNG). To show it in the chat, put this line on its own line in your reply:\n%s", path, size[0], size[1], picture.line), picture, toolSucceeded()
}

// madePicture is a picture generate_image saved this turn and the reply line
// that shows it.
type madePicture struct{ path, line string }

func failPicture(reason string) (string, madePicture, toolEnd) {
	text, end := failWith(reason)
	return text, madePicture{}, end
}

// unshownPictures are the lines for the pictures made this turn that reply
// does not show, each on its own line after a blank one, or "" when it shows
// them all. A model that announces a picture without copying its line would
// otherwise leave the chat without it. File names carry a random suffix, so
// a reply that names the file shows that picture however it wrote the line.
func unshownPictures(made []madePicture, reply string) string {
	var lines []string
	for _, p := range made {
		if !strings.Contains(reply, filepath.Base(p.path)) {
			lines = append(lines, p.line)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n" + strings.Join(lines, "\n")
}

// pictureFileName is a short name from the prompt's first words and a random
// suffix, so pictures made from one prompt never overwrite each other.
func pictureFileName(prompt string) string {
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(prompt), func(r rune) bool {
		return !(r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)))
	}) {
		words = append(words, w)
		if len(words) == 5 {
			break
		}
	}
	if len(words) == 0 {
		words = []string{"picture"}
	}
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	return strings.Join(words, "-") + "-" + hex.EncodeToString(suffix) + ".png"
}

// generatedCaption is the prompt's first few words, safe inside ![...].
func generatedCaption(prompt string) string {
	words := strings.Fields(strings.NewReplacer("[", "", "]", "", "(", "", ")", "").Replace(prompt))
	if len(words) > 8 {
		words = words[:8]
	}
	return strings.TrimRight(strings.Join(words, " "), ".,;:")
}
