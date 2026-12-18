package dto

type QuestaoPersonalizada struct {
	Pergunta string   `json:"pergunta" validate:"required,min=1,max=2000"`
	Tipo     string   `json:"tipo" validate:"required,max=100"`
	Opcoes   []string `json:"opcoes,omitempty"`
}

type QuestoesRequest struct {
	JobId    string                 `json:"jobId" validate:"required,uuid"`
	Questoes []QuestaoPersonalizada `json:"questoes" validate:"required,min=1,dive"`
}

type RespostaQuestao struct {
	Pergunta string `json:"pergunta"`
	Resposta string `json:"resposta"`
}

type RespostasRequest struct {
	Respostas []RespostaQuestao `json:"respostas"`
}
