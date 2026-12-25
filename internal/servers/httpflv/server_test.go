package httpflv

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/bluenviron/mediamtx/internal/auth"
	"github.com/bluenviron/mediamtx/internal/conf"
	"github.com/bluenviron/mediamtx/internal/defs"
	"github.com/bluenviron/mediamtx/internal/externalcmd"
	"github.com/bluenviron/mediamtx/internal/stream"
	"github.com/bluenviron/mediamtx/internal/test"
	"github.com/bluenviron/mediamtx/internal/unit"
)

type dummyPathManager struct {
	addReaderImpl func(req defs.PathAddReaderReq) (*defs.PathAddReaderRes, error)
}

func (pm *dummyPathManager) AddReader(req defs.PathAddReaderReq) (*defs.PathAddReaderRes, error) {
	return pm.addReaderImpl(req)
}

type dummyPath struct{}

func (pa *dummyPath) Name() string                                  { return "teststream" }
func (pa *dummyPath) SafeConf() *conf.Path                          { return &conf.Path{} }
func (pa *dummyPath) ExternalCmdEnv() externalcmd.Environment       { return nil }
func (pa *dummyPath) RemovePublisher(_ defs.PathRemovePublisherReq) {}
func (pa *dummyPath) RemoveReader(_ defs.PathRemoveReaderReq)       {}

func TestServerNoOnePublishing(t *testing.T) {
	pathManager := &dummyPathManager{
		addReaderImpl: func(_ defs.PathAddReaderReq) (*defs.PathAddReaderRes, error) {
			return nil, &defs.PathNoStreamAvailableError{PathName: "teststream"}
		},
	}

	s := &Server{
		Address:         "127.0.0.1:9601",
		Encryption:      false,
		AllowOrigins:    []string{"*"},
		ReadTimeout:     conf.Duration(10 * time.Second),
		WriteTimeout:    conf.Duration(10 * time.Second),
		ExternalCmdPool: &externalcmd.Pool{},
		PathManager:     pathManager,
		Parent:          &test.ServerParent{},
	}
	err := s.Initialize()
	require.NoError(t, err)
	defer s.Close()

	res, err := http.Get("http://127.0.0.1:9601/teststream.flv")
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusNotFound, res.StatusCode)
}

func TestServerRead(t *testing.T) {
	for _, expired := range []bool{false, true} {
		t.Run(map[bool]string{false: "no_expiration", true: "auth_expiration"}[expired], func(t *testing.T) {
			medias := []*description.Media{{
				Formats: []format.Format{test.FormatH264},
			}}

			strm := &stream.Stream{
				OrigDesc:          &description.Session{Medias: medias},
				WriteQueueSize:    512,
				UDPMaxPayloadSize: 1450,
				Parent:            test.NilLogger,
			}
			err := strm.Initialize()
			require.NoError(t, err)

			subStream := &stream.SubStream{Stream: strm}
			err = subStream.Initialize()
			require.NoError(t, err)

			pa := &dummyPath{}

			pathManager := &dummyPathManager{
				addReaderImpl: func(req defs.PathAddReaderReq) (*defs.PathAddReaderRes, error) {
					require.NotNil(t, req.AccessRequest.Credentials)
					res := &defs.PathAddReaderRes{Path: pa, Stream: strm, AuthRes: &auth.Result{}}
					if expired {
						expiresAt := time.Now().Add(500 * time.Millisecond)
						res.AuthRes.ExpiresAt = &expiresAt
					}
					return res, nil
				},
			}

			s := &Server{
				Address:         "127.0.0.1:9602",
				Encryption:      false,
				AllowOrigins:    []string{"*"},
				ReadTimeout:     conf.Duration(10 * time.Second),
				WriteTimeout:    conf.Duration(10 * time.Second),
				ExternalCmdPool: &externalcmd.Pool{},
				PathManager:     pathManager,
				Parent:          &test.ServerParent{},
			}
			err = s.Initialize()
			require.NoError(t, err)
			defer s.Close()

			client := &http.Client{Timeout: 5 * time.Second}
			res, err := client.Get("http://127.0.0.1:9602/teststream.flv")
			require.NoError(t, err)
			defer res.Body.Close()
			require.Equal(t, http.StatusOK, res.StatusCode)
			require.Equal(t, "video/x-flv", res.Header.Get("Content-Type"))

			br := bufio.NewReader(res.Body)

			header := make([]byte, 13)
			_, err = io.ReadFull(br, header)
			require.NoError(t, err)
			require.Equal(t, []byte("FLV"), header[:3])

			// a non-IDR frame before any IDR must not produce a tag
			subStream.WriteUnit(medias[0], medias[0].Formats[0], &unit.Unit{
				PTS:     0,
				Payload: unit.PayloadH264{{0x61, 0x00}},
			})

			subStream.WriteUnit(medias[0], medias[0].Formats[0], &unit.Unit{
				PTS:     90000,
				Payload: unit.PayloadH264{{0x65, 0x00}},
			})

			tagHeader := make([]byte, 11)
			_, err = io.ReadFull(br, tagHeader)
			require.NoError(t, err)
			require.Equal(t, byte(9), tagHeader[0]) // video tag

			if expired {
				_, err = io.ReadAll(br)
				require.NoError(t, err)
			}

		})
	}
}

func TestServerReadWebSocket(t *testing.T) {
	medias := []*description.Media{{
		Formats: []format.Format{test.FormatH264},
	}}

	strm := &stream.Stream{
		OrigDesc:          &description.Session{Medias: medias},
		WriteQueueSize:    512,
		UDPMaxPayloadSize: 1450,
		Parent:            test.NilLogger,
	}
	err := strm.Initialize()
	require.NoError(t, err)

	subStream := &stream.SubStream{Stream: strm}
	err = subStream.Initialize()
	require.NoError(t, err)

	pa := &dummyPath{}

	pathManager := &dummyPathManager{
		addReaderImpl: func(req defs.PathAddReaderReq) (*defs.PathAddReaderRes, error) {
			require.NotNil(t, req.AccessRequest.Credentials)
			require.Equal(t, "alice", req.AccessRequest.Credentials.User)
			require.Equal(t, "secret", req.AccessRequest.Credentials.Pass)
			require.Empty(t, req.AccessRequest.Query)
			return &defs.PathAddReaderRes{Path: pa, Stream: strm, AuthRes: &auth.Result{}}, nil
		},
	}

	s := &Server{
		Address:         "127.0.0.1:9603",
		Encryption:      false,
		AllowOrigins:    []string{"*"},
		ReadTimeout:     conf.Duration(10 * time.Second),
		WriteTimeout:    conf.Duration(10 * time.Second),
		ExternalCmdPool: &externalcmd.Pool{},
		PathManager:     pathManager,
		Parent:          &test.ServerParent{},
	}
	err = s.Initialize()
	require.NoError(t, err)
	defer s.Close()

	u := url.URL{
		Scheme:   "ws",
		Host:     "127.0.0.1:9603",
		Path:     "/teststream.flv",
		RawQuery: url.Values{"authorization": {"Bearer alice:secret"}}.Encode(),
	}
	conn, res, err := websocket.DefaultDialer.Dial(u.String(), nil)
	require.NoError(t, err)
	defer conn.Close()
	require.Equal(t, http.StatusSwitchingProtocols, res.StatusCode)

	err = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	require.NoError(t, err)

	msgType, header, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, msgType)
	require.Len(t, header, 13)
	require.Equal(t, []byte("FLV"), header[:3])

	// a non-IDR frame before any IDR must not produce a tag
	subStream.WriteUnit(medias[0], medias[0].Formats[0], &unit.Unit{
		PTS:     0,
		Payload: unit.PayloadH264{{0x61, 0x00}},
	})

	subStream.WriteUnit(medias[0], medias[0].Formats[0], &unit.Unit{
		PTS:     90000,
		Payload: unit.PayloadH264{{0x65, 0x00}},
	})

	msgType, tag, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, msgType)
	require.Greater(t, len(tag), 11)
	require.Equal(t, byte(9), tag[0]) // video tag
}

func TestGatedWriterHeaderOrderingAndError(t *testing.T) {
	t.Run("tag_waits_for_header", func(t *testing.T) {
		var buf bytes.Buffer
		gw := &gatedWriter{w: &buf}

		gw.mu.Lock()
		done := make(chan error, 1)
		go func() {
			_, err := gw.Write([]byte("tag"))
			done <- err
		}()

		select {
		case err := <-done:
			t.Fatalf("tag write completed before header unlock: %v", err)
		case <-time.After(20 * time.Millisecond):
		}

		_, err := buf.Write([]byte("FLV"))
		require.NoError(t, err)
		gw.mu.Unlock()

		require.NoError(t, <-done)
		require.Equal(t, "FLVtag", buf.String())
	})

	t.Run("header_error_blocks_tag", func(t *testing.T) {
		var buf bytes.Buffer
		gw := &gatedWriter{w: &buf}
		headerErr := errors.New("broken pipe")

		gw.mu.Lock()
		gw.headerErr = headerErr
		gw.mu.Unlock()

		_, err := gw.Write([]byte("tag"))
		require.ErrorIs(t, err, headerErr)
		require.Empty(t, buf.String())
	})
}
