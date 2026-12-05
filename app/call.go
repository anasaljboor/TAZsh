package app

import (
	"context"

	"google.golang.org/protobuf/proto"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

// method is one entry of the registry: how to decode its request and run it.
type method struct {
	newReq func() proto.Message
	run    func(a *App, ctx context.Context, req proto.Message) (proto.Message, error)
}

func handler[Req, Resp proto.Message](f func(*App, context.Context, Req) (Resp, error)) method {
	return method{
		newReq: func() proto.Message { var r Req; return r.ProtoReflect().New().Interface() },
		run: func(a *App, ctx context.Context, req proto.Message) (proto.Message, error) {
			return f(a, ctx, req.(Req)) //nolint:forcetypeassert // newReq made it
		},
	}
}

// methods maps every Call method name to its typed method; one name each.
var methods = map[string]method{
	"catalog.get":     handler((*App).GetCatalog),
	"catalog.import":  handler((*App).Import),
	"host.resolve":    handler((*App).ResolveHost),
	"host.lookup":     handler((*App).LookupHost),
	"host.add":        handler((*App).AddHost),
	"host.edit":       handler((*App).EditHost),
	"host.move":       handler((*App).MoveHost),
	"host.remove":     handler((*App).RemoveHost),
	"group.lookup":    handler((*App).LookupGroup),
	"group.add":       handler((*App).AddGroup),
	"group.edit":      handler((*App).EditGroup),
	"group.remove":    handler((*App).RemoveGroup),
	"identity.lookup": handler((*App).LookupIdentity),
	"identity.add":    handler((*App).AddIdentity),
	"identity.edit":   handler((*App).EditIdentity),
	"identity.remove": handler((*App).RemoveIdentity),
	"session.plan":    handler((*App).PlanSession),
	"session.open":    handler((*App).OpenSession),
	"session.input":   handler((*App).SessionInput),
	"session.resize":  handler((*App).ResizeSession),
	"session.close":   handler((*App).CloseSession),
}

// Call runs a method with an encoded request and returns the encoded response: the
// message form of the typed methods, for bridges. On failure it returns the encoded
// pb.Error and the *Error itself; an unknown method is INVALID_ARGUMENT.
func (a *App) Call(ctx context.Context, name string, req []byte) ([]byte, error) {
	resp, err := a.call(ctx, name, req)
	if err != nil {
		e := asError(err)
		b, merr := proto.Marshal(e.Proto())
		if merr != nil {
			return nil, errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "encode error: %v", merr)
		}
		return b, e
	}
	b, err := proto.Marshal(resp)
	if err != nil {
		e := errorf(pb.ErrorCode_ERROR_CODE_INTERNAL, "encode %s response: %v", name, err)
		b, _ = proto.Marshal(e.Proto())
		return b, e
	}
	return b, nil
}

func (a *App) call(ctx context.Context, name string, req []byte) (proto.Message, error) {
	m, ok := methods[name]
	if !ok {
		return nil, invalid("method", "unknown method %q", name)
	}
	msg := m.newReq()
	if err := proto.Unmarshal(req, msg); err != nil {
		return nil, invalid("request", "decode %s request: %v", name, err)
	}
	return m.run(a, ctx, msg)
}
