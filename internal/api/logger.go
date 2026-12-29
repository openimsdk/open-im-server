// Copyright © 2026 OpenIM. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package api

import (
	"bytes"
	"io"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/openimsdk/open-im-server/v3/pkg/util/logredact"
	"github.com/openimsdk/protocol/constant"
	"github.com/openimsdk/tools/apiresp"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/log"
)

const maxLoggedBody = 1024 * 1024 * 16

// ginLogger does the same as GinLogger of the tools module, but masks credentials and message content.
func ginLogger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		httpID := uuid.New().String()
		c.Writer.Header().Set("X-HTTP-ID", httpID)
		operationID := c.Request.Header.Get(constant.OperationID)
		requestURI := logredact.URI(c.Request.RequestURI)
		log.ZDebug(c, "http request received", "httpID", httpID,
			"operationID", operationID,
			"httpProto", c.Request.Proto, "remoteAddr", c.Request.RemoteAddr,
			"forwardedFor", c.Request.Header.Get("X-Forwarded-For"),
			"contentEncoding", c.Request.Header.Get("Content-Encoding"),
			"contentType", c.Request.Header.Get("Content-Type"),
			"contentLength", c.Request.ContentLength,
			"method", c.Request.Method, "host", c.Request.Host,
			"requestURI", requestURI)
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxLoggedBody))
		if err != nil {
			log.ZWarn(c, "read request body failed", err, "httpID", httpID, "operationID", operationID, "method", c.Request.Method, "requestURI", requestURI, "cost", time.Since(start))
			c.Abort()
			apiresp.GinError(c, errs.ErrArgs.WrapMsg("read http request body failed"))
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewBuffer(body))
		log.ZInfo(c, "http request body", "httpID", httpID, "operationID", operationID, "method", c.Request.Method, "requestURI", requestURI, "reqBody", logredact.Value(body), "cost", time.Since(start))
		response := &httpResponse{
			ResponseWriter: c.Writer,
		}
		c.Writer = response
		c.Next()
		fields := []any{"httpID", httpID, "operationID", operationID, "method", c.Request.Method, "requestURI", requestURI, "status", c.Writer.Status(), "cost", time.Since(start), "reqBody", logredact.Value(body), "respBody", logredact.Value(response.buf.Bytes())}
		if location := response.Header().Get("Location"); location != "" {
			// The query of an object URL contains its signature.
			fields = append(fields, "location", logredact.WithoutQuery(location))
		}
		log.ZInfo(c, "http request processed", fields...)
	}
}

type httpResponse struct {
	gin.ResponseWriter
	buf bytes.Buffer
}

func (r *httpResponse) Write(b []byte) (int, error) {
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}
