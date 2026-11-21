package api

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/SreshthTiwari/fleetManagementSystem/internal/db"
	"github.com/SreshthTiwari/fleetManagementSystem/internal/fleet"
	pb "github.com/SreshthTiwari/fleetManagementSystem/internal/gen/fleetv1"
)

// GRPCServer exposes the Service over gRPC.
type GRPCServer struct {
	pb.UnimplementedFleetServiceServer
	svc *Service
}

// NewGRPCServer builds a gRPC server with bearer-token auth interceptors.
func NewGRPCServer(svc *Service, auth *Auth) *grpc.Server {
	check := func(ctx context.Context, roles ...Role) error {
		if len(auth.tokens) == 0 {
			return nil
		}
		md, _ := metadata.FromIncomingContext(ctx)
		var tok string
		if v := md.Get("authorization"); len(v) > 0 {
			tok = v[0]
		}
		if len(tok) > 7 && tok[:7] == "Bearer " {
			tok = tok[7:]
		}
		role, ok := auth.tokens[tok]
		if !ok {
			return status.Error(codes.Unauthenticated, "invalid token")
		}
		for _, r := range roles {
			if r == role {
				return nil
			}
		}
		return status.Error(codes.PermissionDenied, "role not permitted")
	}
	s := grpc.NewServer(
		grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
			roles := anyRole
			if info.FullMethod == "/fleet.v1.FleetService/RequestRide" {
				roles = opsOnly
			}
			if err := check(ctx, roles...); err != nil {
				return nil, err
			}
			return h(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
			if err := check(ss.Context(), anyRole...); err != nil {
				return err
			}
			return h(srv, ss)
		}),
	)
	pb.RegisterFleetServiceServer(s, &GRPCServer{svc: svc})
	return s
}

func grpcErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrBadRequest):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrNoVehicle):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, ErrConflict):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, ErrUnavailable):
		return status.Error(codes.Unavailable, err.Error())
	}
	return status.Error(codes.Internal, "internal error")
}

func toPB(s fleet.State) *pb.Vehicle {
	return &pb.Vehicle{Id: s.ID, Lat: s.Lat, Lon: s.Lon, SpeedKph: s.SpeedKph, HeadingDeg: s.HeadingDeg,
		BatteryPct: s.BatteryPct, MotorTempC: s.MotorTempC, Status: s.StatusStr, TripId: s.TripID,
		Online: s.Online, LastSeenUnixMs: s.LastSeen.UnixMilli()}
}

func (g *GRPCServer) RequestRide(ctx context.Context, r *pb.RequestRideRequest) (*pb.RequestRideResponse, error) {
	t, err := g.svc.RequestRide(ctx, RideRequest{r.PickupLat, r.PickupLon, r.DropLat, r.DropLon, r.IdempotencyKey})
	if err != nil {
		return nil, grpcErr(err)
	}
	out := &pb.RequestRideResponse{TripId: t.ID, Status: t.Status}
	if t.VehicleID != nil {
		out.VehicleId = *t.VehicleID
	}
	if t.ETAPickupS != nil {
		out.EtaPickupSeconds = float64(*t.ETAPickupS)
	}
	return out, nil
}

func (g *GRPCServer) GetVehicle(_ context.Context, r *pb.GetVehicleRequest) (*pb.Vehicle, error) {
	s, ok := g.svc.View.Get(r.Id)
	if !ok {
		return nil, status.Error(codes.NotFound, "vehicle not found")
	}
	return toPB(s), nil
}

func (g *GRPCServer) ListVehicles(_ context.Context, r *pb.ListVehiclesRequest) (*pb.ListVehiclesResponse, error) {
	limit := int(r.Limit)
	if limit <= 0 || limit > 5000 {
		limit = 100
	}
	list, total := g.svc.View.List(r.Status, limit, int(r.Offset))
	out := &pb.ListVehiclesResponse{Total: int32(total)}
	for _, s := range list {
		out.Vehicles = append(out.Vehicles, toPB(s))
	}
	return out, nil
}

func (g *GRPCServer) GetFleetSummary(ctx context.Context, _ *pb.GetFleetSummaryRequest) (*pb.FleetSummary, error) {
	sum := g.svc.View.Summary()
	open, err := db.ListIncidents(ctx, g.svc.PG, db.IncidentFilter{Status: "open", Limit: 500})
	if err != nil {
		return nil, grpcErr(err)
	}
	out := &pb.FleetSummary{Total: int32(sum.Total), OpenIncidents: int32(len(open)),
		AvgBatteryPct: sum.AvgBattery, ByStatus: map[string]int32{}}
	for k, v := range sum.ByStatus {
		out.ByStatus[k] = int32(v)
	}
	return out, nil
}

func (g *GRPCServer) StreamIncidents(r *pb.StreamIncidentsRequest, stream pb.FleetService_StreamIncidentsServer) error {
	ch, cancel := g.svc.Hub.SubscribeIncidents()
	defer cancel()
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case in := <-ch:
			if int32(in.Severity) < r.MinSeverity {
				continue
			}
			if err := stream.Send(&pb.Incident{Id: in.ID, VehicleId: in.VehicleID, Kind: in.Kind,
				Severity: int32(in.Severity), DetectedAtUnixMs: in.DetectedAt.UnixMilli(),
				Summary: in.Summary, Resolved: in.Resolved}); err != nil {
				return err
			}
		}
	}
}
