package ptah

import "strings"

// The branch of ptah:config has the same two declarations: keep one of them.

// fieldLabels are the labels of common Portuguese names, whose accents a
// column name does not have.
var fieldLabels = map[string]string{
	"nome": "Nome", "usuario": "Usuário", "usuarios": "Usuários", "email": "E-mail", "e_mail": "E-mail", "senha": "Senha", "cpf": "CPF",
	"cnpj": "CNPJ", "rg": "RG", "telefone": "Telefone", "celular": "Celular", "endereco": "Endereço", "cep": "CEP", "cidade": "Cidade",
	"estado": "Estado", "pais": "País", "bairro": "Bairro", "numero": "Número", "complemento": "Complemento", "descricao": "Descrição",
	"observacao": "Observação", "observacoes": "Observações", "situacao": "Situação", "status": "Status", "codigo": "Código", "preco": "Preço",
	"valor": "Valor", "estoque": "Estoque", "quantidade": "Quantidade", "data_nascimento": "Data de Nascimento", "razao_social": "Razão Social",
	"inscricao_estadual": "Inscrição Estadual", "ativo": "Ativo", "categoria": "Categoria",
}

// fieldLabel is the label of a new field: customer_id is Customer.
func fieldLabel(field string) string {
	name := strings.ToLower(strings.TrimSuffix(field, "_id"))
	if label, ok := fieldLabels[name]; ok {
		return label
	}
	return humanize(name)
}
