package mail_test

import (
	"context"
	"fmt"
	"testing/fstest"

	mail "github.com/go-hypercube/hypercube-mail"
	"github.com/go-hypercube/hypercube-mail/mailtest"
)

// ExampleService_Send demonstrates independently usable delivery through a fake.
func ExampleService_Send() {
	recorder := mailtest.NewRecorder()
	s, err := mail.NewService(mail.Options{Transport: recorder, From: mail.Address{Address: "reports@example.com"}})
	if err != nil {
		panic(err)
	}
	err = s.Send(context.Background(), mail.Message{To: []mail.Address{{Address: "reader@example.com"}}, Subject: "Report", Text: "Your report is attached.", Attachments: []mail.Attachment{{Filename: "report.csv", ContentType: "text/csv", Data: []byte("total\n42\n")}}})
	if err != nil {
		panic(err)
	}
	got := recorder.Messages()
	fmt.Println(got[0].From.Address, got[0].Attachments[0].Filename)
	// Output: reports@example.com report.csv
}

// ExampleService_Render demonstrates Markdown, layouts, and application overrides.
func ExampleService_Render() {
	r, err := mail.NewTemplateRenderer(mail.TemplateOptions{Overrides: fstest.MapFS{"report.md": {Data: []byte("# Hello {{md .}}\n\n[View report](https://example.com/report)")}}})
	if err != nil {
		panic(err)
	}
	s, err := mail.NewService(mail.Options{Transport: mailtest.NewRecorder(), Renderer: r})
	if err != nil {
		panic(err)
	}
	content, err := s.Render(context.Background(), mail.Template{Markdown: "report.md", Layout: "layouts/default.html", Data: "Alice"})
	if err != nil {
		panic(err)
	}
	fmt.Println(content.Text)
	// Output:
	// Hello Alice
	//
	// View report (https://example.com/report)
}
