package main

import "strings"

type Variant struct {
	Name                string
	Description         string
	Width               uint8
	Height              uint8
	InitialFEN          string
	AllowDoublePawnPush bool
	AllowCastling       bool
	PromotionPieces     []Piece
	FiftyMoveLimit      uint16
}

var (
	promoStandard = []Piece{PieceQueen, PieceRook, PieceBishop, PieceKnight}
	promoLosAlamo = []Piece{PieceQueen, PieceRook, PieceKnight}

	VariantSilverman4x4 = Variant{
		Name:                "silverman4x4",
		Description:         "David Silverman's 4x4 Chess (rqkr/pppp/PPPP/RQKR)",
		Width:               4,
		Height:              4,
		InitialFEN:          "rqkr/pppp/PPPP/RQKR w - - 0 1",
		AllowDoublePawnPush: false,
		AllowCastling:       false,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	VariantMicrochess4x5 = Variant{
		Name:                "microchess4x5",
		Description:         "Dan Glimne's 4x5 Microchess (knbr/p3/4/3P/RBNK, no castling)",
		Width:               4,
		Height:              5,
		InitialFEN:          "knbr/p3/4/3P/RBNK w - - 0 1",
		AllowDoublePawnPush: false,
		AllowCastling:       false,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	VariantMicrochessRbnk4x5 = Variant{
		Name:                "microchess4x5-rbnk",
		Description:         "4x5 Microchess rbnk layout (rbnk/p3/4/3P/RBNK, no castling)",
		Width:               4,
		Height:              5,
		InitialFEN:          "rbnk/p3/4/3P/RBNK w - - 0 1",
		AllowDoublePawnPush: false,
		AllowCastling:       false,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	VariantSilverman4x5 = Variant{
		Name:                "silverman4x5",
		Description:         "David Silverman's 4x5 Chess (rqkr/pppp/4/PPPP/RQKR, double pawn push)",
		Width:               4,
		Height:              5,
		InitialFEN:          "rqkr/pppp/4/PPPP/RQKR w - - 0 1",
		AllowDoublePawnPush: true,
		AllowCastling:       false,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	VariantGardner5x5 = Variant{
		Name:                "gardner5x5",
		Description:         "Martin Gardner's 5x5 Minichess (rnbqk/ppppp/5/PPPPP/RNBQK)",
		Width:               5,
		Height:              5,
		InitialFEN:          "rnbqk/ppppp/5/PPPPP/RNBQK w - - 0 1",
		AllowDoublePawnPush: false,
		AllowCastling:       false,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	VariantLosAlamos6x6 = Variant{
		Name:                "losalamos6x6",
		Description:         "1956 Los Alamos 6x6 Chess (rnqknr/pppppp/6/6/PPPPPP/RNQKNR, no bishops)",
		Width:               6,
		Height:              6,
		InitialFEN:          "rnqknr/pppppp/6/6/PPPPPP/RNQKNR w - - 0 1",
		AllowDoublePawnPush: false,
		AllowCastling:       false,
		PromotionPieces:     promoLosAlamo,
		FiftyMoveLimit:      100,
	}

	VariantStandard8x8 = Variant{
		Name:                "standard8x8",
		Description:         "Standard 8x8 Chess",
		Width:               8,
		Height:              8,
		InitialFEN:          "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1",
		AllowDoublePawnPush: true,
		AllowCastling:       true,
		PromotionPieces:     promoStandard,
		FiftyMoveLimit:      100,
	}

	AllVariants = []Variant{
		VariantSilverman4x4,
		VariantMicrochess4x5,
		VariantMicrochessRbnk4x5,
		VariantSilverman4x5,
		VariantGardner5x5,
		VariantLosAlamos6x6,
		VariantStandard8x8,
	}
)

func FindVariant(name string) (Variant, bool) {
	for _, v := range AllVariants {
		if strings.EqualFold(v.Name, name) {
			return v, true
		}
	}
	return Variant{}, false
}
