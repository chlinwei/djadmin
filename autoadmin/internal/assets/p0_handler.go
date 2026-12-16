package assets

import (
	"autoadmin/internal/api/batchcrud"
	"autoadmin/internal/api/response"
	"autoadmin/internal/shared/batchwrite"

	"github.com/gin-gonic/gin"
)

func (handler *Handler) DeleteCredentials(context *gin.Context) {
	ids, ok := batchDeleteIDs(context)
	if !ok {
		return
	}
	ids = batchwrite.UniqueIDs(ids)
	err := handler.service.DeleteCredentials(context.Request.Context(), ids)
	response.Batch(context, batchcrud.AtomicResults(ids, err))
}

func (handler *Handler) HostGroupTree(context *gin.Context) {
	tree, err := handler.service.HostGroupTree(context.Request.Context())
	respond(context, tree, err)
}

func (handler *Handler) HostDeleteReferences(context *gin.Context) {
	context.Header("Cache-Control", "no-store")
	ids, err := requiredIDListQuery(context, "ids")
	if err != nil || len(ids) > 100 {
		respond(context, nil, ErrInvalid)
		return
	}
	references, err := handler.service.repository.queries.ListHostDeleteReferences(context.Request.Context(), batchwrite.UniqueIDs(ids))
	respond(context, gin.H{"references": references}, err)
}
