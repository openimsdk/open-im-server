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

package startrpc

import (
	"context"
	"time"

	"github.com/openimsdk/open-im-server/v3/pkg/util/logredact"
	"github.com/openimsdk/tools/errs"
	"github.com/openimsdk/tools/log"
	"google.golang.org/grpc"
)

// The interceptors in this file do the same as those of the tools module, but mask credentials and message content.

func grpcServerLogger() grpc.ServerOption {
	return grpc.ChainUnaryInterceptor(logServerCall)
}

func logServerCall(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	log.ZInfo(ctx, "rpc server request", "method", info.FullMethod, "req", logredact.Value(req))
	start := time.Now()
	resp, err := handler(ctx, req)
	if err == nil {
		log.ZInfo(ctx, "rpc server response success", "method", info.FullMethod, "cost", time.Since(start), "req", logredact.Value(req), "resp", logredact.Value(resp))
	} else {
		log.ZError(ctx, "rpc server response error", err, "method", info.FullMethod, "cost", time.Since(start), "req", logredact.Value(req))
	}
	return resp, err
}

func grpcServerPanicCapture() grpc.ServerOption {
	return grpc.ChainUnaryInterceptor(captureServerPanic)
}

func captureServerPanic(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errs.ErrPanic(r)
			log.ZPanic(ctx, "rpc server panic", err, "method", info.FullMethod, "req", logredact.Value(req))
		}
	}()
	return handler(ctx, req)
}

func grpcClientLogger() grpc.DialOption {
	return grpc.WithChainUnaryInterceptor(logClientCall)
}

func logClientCall(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
	log.ZInfo(ctx, "rpc client request", "method", method, "req", logredact.Value(req))
	start := time.Now()
	err := invoker(ctx, method, req, reply, cc, opts...)
	if err == nil {
		log.ZInfo(ctx, "rpc client response success", "method", method, "cost", time.Since(start), "req", logredact.Value(req), "resp", logredact.Value(reply))
	} else {
		log.ZError(ctx, "rpc client response error", err, "method", method, "cost", time.Since(start), "req", logredact.Value(req))
	}
	return err
}
