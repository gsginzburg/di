package di

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type poolConfiguration struct {
	URL      string
	MaxConns int
}

type configuredPrototype struct {
	_             Scope `di.scope:"prototype"`
	configuration *poolConfiguration
}

func (p *configuredPrototype) Configure(configuration *poolConfiguration) error {
	p.configuration = configuration
	return nil
}

type configurationLookupBean struct {
	prototype *configuredPrototype
}

func (b *configurationLookupBean) Configure(*poolConfiguration) error {
	prototype, err := GetInstanceSafe("prototype")
	if err == nil {
		b.prototype = prototype.(*configuredPrototype)
	}
	return err
}

// Configure is a lifecycle callback, so it may look up beans whose own
// Configure has not run yet without deadlocking the container.
func TestConfigureCanLookUpConfiguredBeans(t *testing.T) {
	defer resetContainer()
	configuration := &poolConfiguration{URL: "postgres://db"}
	require.NoError(t, RegisterBeanConfiguration(configuration))
	_, err := RegisterBean("bean", reflect.TypeFor[*configurationLookupBean]())
	require.NoError(t, err)
	_, err = RegisterBean("prototype", reflect.TypeFor[*configuredPrototype]())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- InitializeContainer() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Configure deadlocked on a bean lookup")
	}
	require.Same(t, configuration, GetInstance("bean").(*configurationLookupBean).prototype.configuration)
}
